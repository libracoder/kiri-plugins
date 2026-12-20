// Cloudflare Tunnel for Kiri: a container plugin that runs real cloudflared
// connectors for the containers you share.
//
// Kiri sends jobs as JSON lines on stdin; answers and host calls go out on
// stdout. Quick tunnels need no account: cloudflared gets a random
// trycloudflare.com address. Named tunnels use your API token (a secret
// setting, read with settings.get) to create a tunnel, its ingress rule and a
// proxied DNS record on your zone, then run cloudflared with the tunnel's
// token. Stopping a share only stops cloudflared: the tunnel and its DNS record
// stay in the account, and the next share of the same container port runs the
// same tunnel again. Removing them made the address fail between shares: a name
// that goes missing is remembered as missing by browsers and resolvers for up to
// half an hour, and a record pointed at a new tunnel takes Cloudflare about a
// minute to follow.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const api = "https://api.cloudflare.com/client/v4"

type job struct {
	ID       string         `json:"job"`
	Kind     string         `json:"kind"`
	Page     string         `json:"page"`
	Action   string         `json:"action"`
	Event    string         `json:"event"`
	Target   map[string]any `json:"target"`
	Values   map[string]any `json:"values"`
	Settings map[string]any `json:"settings"`
	Data     map[string]any `json:"data"`
}

// ---------- wire ----------

type wire struct {
	in     *bufio.Scanner
	mu     sync.Mutex
	seq    int
	queued [][]byte
}

func (w *wire) send(v any) {
	b, _ := json.Marshal(v)
	w.mu.Lock()
	os.Stdout.Write(append(b, '\n'))
	w.mu.Unlock()
}

// call runs one host call and waits for its answer, queueing any job that
// arrives meanwhile.
func (w *wire) call(op string, args any) (any, error) {
	w.seq++
	cid := fmt.Sprintf("c%d", w.seq)
	if args == nil {
		args = map[string]any{}
	}
	w.send(map[string]any{"call": cid, "op": op, "args": args})
	for w.in.Scan() {
		raw := append([]byte(nil), w.in.Bytes()...)
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		if m["call"] == cid {
			if why, ok := m["refused"].(string); ok {
				return nil, fmt.Errorf("Kiri refused %s: %s", op, why)
			}
			if e, ok := m["error"].(string); ok {
				return nil, errors.New(e)
			}
			return m["result"], nil
		}
		if _, ok := m["job"].(string); ok {
			w.queued = append(w.queued, raw)
		}
	}
	return nil, io.EOF
}

var host *wire

func logf(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }

// ---------- Cloudflare API through Kiri's http.fetch ----------

type cfErr struct{ msg string }

func (e cfErr) Error() string { return e.msg }

// cf is a variable so tests can stand in for Cloudflare.
var cf = cfCall

func cfCall(token, method, path string, body any) (map[string]any, error) {
	args := map[string]any{
		"method":  method,
		"url":     api + path,
		"headers": map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json"},
	}
	if body != nil {
		b, _ := json.Marshal(body)
		args["body"] = string(b)
	}
	res, err := host.call("http.fetch", args)
	if err != nil {
		return nil, err
	}
	r, _ := res.(map[string]any)
	text, _ := r["body"].(string)
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return nil, fmt.Errorf("Cloudflare answered %v with no JSON", r["status"])
	}
	if ok, _ := out["success"].(bool); !ok {
		msgs := []string{}
		if es, ok := out["errors"].([]any); ok {
			for _, e := range es {
				if m, ok := e.(map[string]any); ok {
					msgs = append(msgs, fmt.Sprint(m["message"]))
				}
			}
		}
		if len(msgs) == 0 {
			msgs = append(msgs, fmt.Sprintf("HTTP %v", r["status"]))
		}
		return out, cfErr{"Cloudflare: " + strings.Join(msgs, "; ")}
	}
	return out, nil
}

func secret() string {
	res, err := host.call("settings.get", nil)
	if err != nil {
		return ""
	}
	m, _ := res.(map[string]any)
	s, _ := m["api_token"].(string)
	return strings.TrimSpace(s)
}

type zone struct{ ID, Name, AccID, AccName string }

func findZone(token, domain string) (zone, error) {
	out, err := cf(token, "GET", "/zones?name="+url.QueryEscape(domain), nil)
	if err != nil {
		return zone{}, err
	}
	list, _ := out["result"].([]any)
	if len(list) == 0 {
		return zone{}, cfErr{fmt.Sprintf("This token can't see a zone called %s", domain)}
	}
	z, _ := list[0].(map[string]any)
	acc, _ := z["account"].(map[string]any)
	found := zone{ID: str(z["id"]), Name: str(z["name"]), AccID: str(acc["id"]), AccName: str(acc["name"])}
	// Its ids go into request paths from here on: only ones shaped like Cloudflare's.
	if !safeID.MatchString(found.ID) || !safeID.MatchString(found.AccID) {
		return zone{}, cfErr{"Cloudflare gave an id for " + domain + " that isn't one of its own"}
	}
	return found, nil
}

// ---------- tunnels ----------

type tunnel struct {
	Name     string `json:"container"`
	Port     int    `json:"port"`
	Kind     string `json:"kind"` // quick | named
	URL      string `json:"url"`
	Host     string `json:"host"`
	Target   string `json:"target"`
	TunnelID string `json:"tunnel_id,omitempty"`
	Started  int64  `json:"started"`
	cmd      *exec.Cmd
	done     chan struct{}
}

var tunnels = map[string]*tunnel{}

func save() {
	list := []*tunnel{}
	for _, t := range tunnels {
		list = append(list, t)
	}
	_, _ = host.call("store.set", map[string]any{"key": "tunnels", "value": list})
}

func status() {
	n := len(tunnels)
	if n == 0 {
		_, _ = host.call("status.set", nil)
		return
	}
	names := []string{}
	for k := range tunnels {
		names = append(names, k)
	}
	sort.Strings(names)
	lines := []any{}
	for _, k := range names {
		t := tunnels[k]
		lines = append(lines, map[string]any{"text": t.Host + " → " + t.Name, "tone": "good"})
	}
	_, _ = host.call("status.set", map[string]any{
		"text": fmt.Sprintf("%d tunnel%s", n, plural(n)), "tone": "good", "lines": lines,
		"buttons": []any{map[string]any{"label": "Open in Share", "go": "view:share:cloudflare-tunnel"}},
	})
}

var (
	quickURL   = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
	registered = regexp.MustCompile(`(?i)registered tunnel connection`)
	dnsLabel   = regexp.MustCompile(`[^a-z0-9-]+`)
	logPrefix  = regexp.MustCompile(`^\S+Z [A-Z]{3} `) // cloudflared's time and level
	connector  = regexp.MustCompile(`(?i)Generated Connector ID: ([0-9a-f-]{36})`)
)

// connectors remembers, for each named tunnel this plugin has run, the ids
// cloudflared gave its last few connectors here (tunnel id to connector ids, kept
// in the store). Cloudflare goes on listing a connector for a while after it has
// stopped; this is how a share tells its own connectors, running or just stopped,
// from one on another computer.
var connectors = map[string][]string{}

// ownConnector says whether this plugin ran that connector on that tunnel.
func ownConnector(mine map[string][]string, tunnelID, connectorID string) bool {
	for _, c := range mine[tunnelID] {
		if connectorID != "" && strings.EqualFold(c, connectorID) {
			return true
		}
	}
	return false
}

// whyStopped turns the last line cloudflared wrote before it gave up into the
// share's error. Kiri's window shows about 120 characters of it.
func whyStopped(last string) error {
	if strings.Contains(last, "status 429") {
		return errors.New("Cloudflare is refusing new Quick tunnels for now (too many requests); try later, or use a Named tunnel")
	}
	if last == "" {
		return errors.New("cloudflared stopped before the tunnel was up (see Activity for its log)")
	}
	text := []rune(strings.TrimSpace(logPrefix.ReplaceAllString(last, "")))
	if len(text) > 300 {
		text = append(text[:300], '…')
	}
	return errors.New("cloudflared: " + string(text))
}

// cloudflared is the program's path; tests put their own in its place.
var cloudflared = "/usr/local/bin/cloudflared"

// runConnector starts cloudflared and waits until it has a connection to
// Cloudflare's edge (and, for Quick tunnels, its address). It also returns the
// connector id cloudflared says it generated.
func runConnector(args []string, env []string, wantQuick bool, wait time.Duration) (*exec.Cmd, chan struct{}, string, string, error) {
	cmd := exec.Command(cloudflared, args...)
	cmd.Env = append([]string{"HOME=/tmp", "TUNNEL_TRANSPORT_PROTOCOL=auto"}, env...)
	pr, pw := io.Pipe()
	cmd.Stderr = pw
	cmd.Stdout = pw
	if err := cmd.Start(); err != nil {
		return nil, nil, "", "", fmt.Errorf("couldn't start cloudflared: %v", err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); pw.Close(); close(done) }()
	found := make(chan string, 4)
	up := make(chan struct{}, 1)
	ids := make(chan string, 1)
	last := ""                  // the last line that isn't plain information; read once `read` is closed
	read := make(chan struct{}) // closed when cloudflared's output has been read to its end
	go func() {
		defer close(read)
		// Only the start of a very long line is kept: a Scanner would stop there,
		// and cloudflared would wait forever for the rest to be read.
		r := bufio.NewReader(pr)
		for rest := false; ; {
			start, more, err := r.ReadLine()
			if err != nil {
				return
			}
			skip := rest
			if rest = more; skip {
				continue
			}
			line := string(start)
			logf("cloudflared: %s", line)
			if strings.TrimSpace(line) != "" && !strings.Contains(line, " INF ") && !strings.HasPrefix(line, "See 'cloudflared") {
				last = line
			}
			if u := quickURL.FindString(line); u != "" && !strings.Contains(line, "api.trycloudflare.com") {
				select {
				case found <- u:
				default:
				}
			}
			if m := connector.FindStringSubmatch(line); m != nil {
				select {
				case ids <- strings.ToLower(m[1]):
				default:
				}
			}
			if registered.MatchString(line) {
				select {
				case up <- struct{}{}:
				default:
				}
			}
		}
	}()
	deadline := time.After(wait)
	addr, id := "", ""
	isUp := false
	for {
		if isUp && (!wantQuick || addr != "") {
			if id == "" {
				select {
				case id = <-ids:
				default:
				}
			}
			return cmd, done, addr, id, nil
		}
		select {
		case u := <-found:
			addr = u
		case id = <-ids:
		case <-up:
			isUp = true
		case <-done:
			<-read
			return nil, nil, "", "", whyStopped(last)
		case <-deadline:
			stopCmd(cmd, done)
			return nil, nil, "", "", errors.New("cloudflared didn't connect to Cloudflare in time")
		}
	}
}

func stopCmd(cmd *exec.Cmd, done chan struct{}) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

func targetPort(j job) int {
	if n := num(j.Values["port"]); n > 0 {
		return n
	}
	if ps, ok := j.Target["ports"].([]any); ok {
		for _, p := range ps {
			if m, ok := p.(map[string]any); ok && num(m["public"]) > 0 {
				if n := num(m["private"]); n > 0 {
					return n
				}
			}
		}
	}
	return 0
}

func open(j job) (map[string]any, error) {
	name := strings.TrimPrefix(str(j.Target["name"]), "/")
	if name == "" {
		return nil, errors.New("No container to share")
	}
	if t := tunnels[name]; t != nil {
		return map[string]any{"url": t.URL, "toast": map[string]any{"text": name + " is already live at " + t.URL, "tone": "info"}}, nil
	}
	port := targetPort(j)
	if port == 0 {
		return nil, errors.New(name + " has no published port to share")
	}
	kind := firstNonEmpty(str(j.Values["kind"]), str(j.Settings["kind"]), "quick")
	domain := strings.ToLower(strings.TrimSpace(str(j.Settings["domain"])))

	// Kiri resolves the published port and records the share as starting.
	res, err := host.call("tunnel.start", map[string]any{"container": name, "port": port, "label": "Cloudflare", "url": ""})
	if err != nil {
		return nil, err
	}
	r, _ := res.(map[string]any)
	target := str(r["target_url"])
	if target == "" {
		_, _ = host.call("tunnel.stop", map[string]any{"container": name})
		return nil, errors.New("Kiri gave no address for the container's port")
	}
	t := &tunnel{Name: name, Port: port, Kind: kind, Target: target, Started: time.Now().Unix()}
	fail := func(err error) (map[string]any, error) {
		_, _ = host.call("tunnel.stop", map[string]any{"container": name})
		return nil, err
	}

	if kind == "named" {
		token := secret()
		if token == "" {
			return fail(errors.New("Add your Cloudflare API token in Settings › Plugins › Cloudflare Tunnel first"))
		}
		if domain == "" {
			return fail(errors.New("Set the domain in Cloudflare Tunnel settings first"))
		}
		z, err := findZone(token, domain)
		if err != nil {
			return fail(err)
		}
		label := strings.Trim(dnsLabel.ReplaceAllString(strings.ToLower(fmt.Sprintf("%s-%d", name, port)), "-"), "-")
		t.Host = label + "." + z.Name
		comment := "Kiri share of " + name + ":" + fmt.Sprint(port)
		found, err := cf(token, "GET", "/zones/"+z.ID+"/dns_records?name="+url.QueryEscape(t.Host), nil)
		if err != nil {
			return fail(err)
		}
		recID, recTunnel, ok := ownRecord(t.Host, comment, found["result"])
		if !ok {
			return fail(errors.New(t.Host + " already has a DNS record that isn't this share's; remove it or rename the container"))
		}
		elsewhere := errors.New(t.Host + " is being shared from another computer right now; stop it there first")
		tunID, busy, err := findTunnel(token, z.AccID, "kiri-"+label, connectors)
		if err != nil {
			return fail(err)
		}
		if busy {
			return fail(elsewhere)
		}
		// A tunnel of that name is this share's only if the plugin ran it before or its own
		// record points at it. One made some other way is left alone.
		if tunID != "" && len(connectors[tunID]) == 0 && recTunnel != tunID {
			return fail(errors.New("Your Cloudflare account already has a tunnel called kiri-" + label + " that this plugin didn't make; remove it or rename the container"))
		}
		for _, other := range tunnels {
			if tunID != "" && other.TunnelID == tunID {
				return fail(errors.New(other.Name + " is already being shared at " + t.Host))
			}
		}
		tunToken := ""
		if tunID == "" {
			out, err := cf(token, "POST", "/accounts/"+z.AccID+"/cfd_tunnel", map[string]any{"name": "kiri-" + label, "config_src": "cloudflare"})
			if err != nil {
				return fail(err)
			}
			tr, _ := out["result"].(map[string]any)
			if tunID = str(tr["id"]); !safeID.MatchString(tunID) {
				return fail(errors.New("Cloudflare didn't give the new tunnel an id"))
			}
			tunToken = str(tr["token"])
		}
		t.TunnelID = tunID
		if tunToken == "" {
			o, err := cf(token, "GET", "/accounts/"+z.AccID+"/cfd_tunnel/"+tunID+"/token", nil)
			if err != nil {
				return fail(err)
			}
			if tunToken = str(o["result"]); tunToken == "" {
				return fail(errors.New("Cloudflare gave no token to run the tunnel with"))
			}
		}
		cfg := map[string]any{"config": map[string]any{"ingress": []any{
			map[string]any{"hostname": t.Host, "service": target},
			map[string]any{"service": "http_status:404"},
		}}}
		if _, err := cf(token, "PUT", "/accounts/"+z.AccID+"/cfd_tunnel/"+tunID+"/configurations", cfg); err != nil {
			return fail(err)
		}
		// The record is made once and then left alone: it already points at this tunnel on
		// every later share. Only a record left pointing at another tunnel is moved.
		rec := map[string]any{"type": "CNAME", "name": t.Host, "content": tunID + ".cfargotunnel.com", "proxied": true, "comment": comment}
		switch {
		case recID == "":
			o, err := cf(token, "POST", "/zones/"+z.ID+"/dns_records", rec)
			if err != nil {
				return fail(err)
			}
			made, _ := o["result"].(map[string]any)
			recID = str(made["id"])
		case recTunnel != tunID:
			if _, err := cf(token, "PATCH", "/zones/"+z.ID+"/dns_records/"+recID, rec); err != nil {
				return fail(err)
			}
		}
		saveTunnel(t)
		cmd, done, _, conn, err := runConnector([]string{"tunnel", "--no-autoupdate", "run"}, []string{"TUNNEL_TOKEN=" + tunToken}, false, 40*time.Second)
		if err != nil {
			delete(tunnels, name)
			save()
			return fail(err)
		}
		if conn != "" {
			// The last few: one just stopped is still listed beside the new one for a while.
			own := append(connectors[tunID], conn)
			if len(own) > 4 {
				own = own[len(own)-4:]
			}
			connectors[tunID] = own
			_, _ = host.call("store.set", map[string]any{"key": "connectors", "value": connectors})
			// Another computer may have started the same share in the same moments: look
			// again now that this connector is on, and give way if it isn't alone.
			if _, busy, err := findTunnel(token, z.AccID, "kiri-"+label, connectors); err != nil || busy {
				stopCmd(cmd, done)
				delete(tunnels, name)
				save()
				if err != nil {
					return fail(err)
				}
				return fail(elsewhere)
			}
		}
		t.cmd, t.done = cmd, done
		t.URL = "https://" + t.Host
	} else {
		cmd, done, addr, _, err := runConnector([]string{"tunnel", "--no-autoupdate", "--url", target}, nil, true, 45*time.Second)
		if err != nil {
			return fail(err)
		}
		t.cmd, t.done, t.URL = cmd, done, addr
		t.Host = strings.TrimPrefix(addr, "https://")
	}
	saveTunnel(t)
	_, _ = host.call("share.changed", map[string]any{"container": name, "state": "live", "url": t.URL})
	go watch(t)
	status()
	return map[string]any{
		"url": t.URL, "id": name, "refresh": true,
		"toast": map[string]any{"text": "Shared " + name + " at " + t.URL, "tone": "good"},
	}, nil
}

// watch only logs: the Go wire can't make host calls outside a job.
func watch(t *tunnel) {
	<-t.done
	logf("cloudflared for %s exited", t.Name)
}

func saveTunnel(t *tunnel) {
	tunnels[t.Name] = t
	save()
}

// safeID is what an id may be made of: letters, digits and dashes, which covers
// every id Cloudflare gives out (hex, or a UUID). An id goes into a request path
// only when it matches, so nothing read back from the API can point a request
// somewhere else.
var safeID = regexp.MustCompile(`^[0-9A-Za-z-]{8,64}$`)

// ownRecord reads the DNS records Cloudflare lists for a share's host. No record:
// the way is clear (ok, no id). One record that is plainly this share's (a CNAME
// for this host with the comment the plugin writes, pointing at a tunnel): ok,
// with its id and that tunnel's. Anything else, or anything unreadable, isn't ours
// to touch (not ok).
func ownRecord(host, comment string, result any) (id, tunnelID string, ok bool) {
	records, isList := result.([]any)
	if !isList || len(records) > 1 {
		return "", "", false
	}
	if len(records) == 0 {
		return "", "", true
	}
	r, _ := records[0].(map[string]any)
	content := strings.ToLower(str(r["content"]))
	tunnelID = strings.TrimSuffix(content, ".cfargotunnel.com")
	if str(r["type"]) != "CNAME" || str(r["comment"]) != comment || !strings.EqualFold(str(r["name"]), host) ||
		!strings.HasSuffix(content, ".cfargotunnel.com") || !safeID.MatchString(tunnelID) || !safeID.MatchString(str(r["id"])) {
		return "", "", false
	}
	return str(r["id"]), tunnelID, true
}

// findTunnel looks for the tunnel an earlier share of the same container port
// made, by its name. id is "" when there is none. busy says a connector that isn't
// one of this plugin's own (mine: tunnel id to connector ids) is on it, so it is
// being shared from another computer; Cloudflare lists a stopped connector for a
// while, and the plugin's own is no reason to refuse. A status it doesn't know, or
// more than one tunnel of that name, is an error: the share is refused.
func findTunnel(token, accID, name string, mine map[string][]string) (id string, busy bool, err error) {
	out, err := cf(token, "GET", "/accounts/"+accID+"/cfd_tunnel?is_deleted=false&name="+url.QueryEscape(name), nil)
	if err != nil {
		return "", false, err
	}
	list, isList := out["result"].([]any)
	if !isList {
		return "", false, errors.New("Cloudflare didn't say whether the tunnel " + name + " exists")
	}
	var tun map[string]any
	for _, v := range list {
		if m, _ := v.(map[string]any); str(m["name"]) == name && m["deleted_at"] == nil {
			if tun != nil {
				return "", false, errors.New("Cloudflare has more than one tunnel called " + name + "; remove the extra ones")
			}
			tun = m
		}
	}
	if tun == nil {
		return "", false, nil
	}
	if id = strings.ToLower(str(tun["id"])); !safeID.MatchString(id) {
		return "", false, errors.New("Cloudflare gave the tunnel " + name + " an id that isn't one of its own")
	}
	// The list of connectors may be left out (Cloudflare marks it as on its way out); the
	// status then decides alone. A list that is there must read as one.
	conns, isList := tun["connections"].([]any)
	if tun["connections"] != nil && !isList {
		return "", false, errors.New("Cloudflare didn't say what is connected to the tunnel " + name)
	}
	others := false
	for _, v := range conns {
		c, _ := v.(map[string]any)
		if !ownConnector(mine, id, str(c["client_id"])) {
			others = true
		}
	}
	st := str(tun["status"])
	if st != "healthy" && st != "degraded" && st != "inactive" && st != "down" {
		return "", false, errors.New("Cloudflare gave the tunnel " + name + " a status this plugin doesn't know: " + st)
	}
	switch {
	case others:
		return id, true, nil
	case st == "healthy" || st == "degraded":
		// Up, and every connector listed is this plugin's stopped one (none listed: can't tell whose).
		return id, len(conns) == 0, nil
	default:
		return id, false, nil
	}
}

func closeShare(name string) (map[string]any, error) {
	t := tunnels[name]
	if t == nil {
		_, _ = host.call("tunnel.stop", map[string]any{"container": name})
		return map[string]any{"refresh": true}, nil
	}
	stopCmd(t.cmd, t.done)
	delete(tunnels, name)
	save()
	_, _ = host.call("tunnel.stop", map[string]any{"container": name})
	status()
	return map[string]any{"refresh": true, "toast": map[string]any{"text": "Stopped sharing " + name, "tone": "good"}}, nil
}

// cleanupLeftovers ends, on Kiri's side, the shares a previous run of the plugin
// left as live (Kiri quit or the plugin was restarted): their connectors died
// with it. Nothing at Cloudflare changes.
func cleanupLeftovers() {
	if c, err := host.call("store.get", map[string]any{"key": "connectors"}); err == nil {
		cm, _ := c.(map[string]any)
		saved, _ := cm["value"].(map[string]any)
		for k, v := range saved {
			ids, _ := v.([]any)
			for _, c := range ids {
				if safeID.MatchString(k) && str(c) != "" {
					connectors[k] = append(connectors[k], str(c))
				}
			}
		}
	}
	res, err := host.call("store.get", map[string]any{"key": "tunnels"})
	if err != nil {
		return
	}
	// Kiri answers store.get with {"value": …}.
	m, _ := res.(map[string]any)
	b, _ := json.Marshal(m["value"])
	var old []*tunnel
	if json.Unmarshal(b, &old) != nil || len(old) == 0 {
		return
	}
	for _, t := range old {
		if t != nil {
			_, _ = host.call("tunnel.stop", map[string]any{"container": t.Name})
		}
	}
	save()
}

func page() map[string]any {
	names := []string{}
	for k := range tunnels {
		names = append(names, k)
	}
	sort.Strings(names)
	rows := []any{}
	for _, k := range names {
		t := tunnels[k]
		kind := "Quick"
		if t.Kind == "named" {
			kind = "Named"
		}
		rows = append(rows, map[string]any{
			"key": t.Name,
			"cells": []any{
				map[string]any{"text": t.Name},
				map[string]any{"link": t.Host, "go": "url:" + t.URL},
				map[string]any{"text": fmt.Sprint(t.Port)},
				map[string]any{"badge": kind, "tone": "info"},
				map[string]any{"muted": since(t.Started)},
			},
			"menu": []any{map[string]any{"label": "Stop sharing", "go": "action:stop:" + t.Name, "ask": "Stop sharing " + t.Name + "?"}},
		})
	}
	return map[string]any{
		"count":    len(tunnels),
		"subtitle": fmt.Sprintf("%d live", len(tunnels)),
		"blocks": []any{
			map[string]any{"table": map[string]any{
				"cols": []string{"Container", "Address", "Port", "Tunnel", "Up"}, "rows": rows,
				"empty": "Nothing shared on Cloudflare yet. Use Share on a running container.",
			}},
		},
	}
}

func check(j job) (map[string]any, error) {
	kind := firstNonEmpty(str(j.Values["kind"]), str(j.Settings["kind"]), "quick")
	domain := strings.TrimSpace(firstNonEmpty(str(j.Values["domain"]), str(j.Settings["domain"])))
	token := strings.TrimSpace(str(j.Values["api_token"]))
	if token == "" {
		token = secret()
	}
	if token == "" {
		if kind == "named" {
			return map[string]any{"ok": false, "errors": map[string]any{"api_token": "Named tunnels need an API token"}}, nil
		}
		return map[string]any{"ok": true, "who": "Quick Tunnels", "detail": "No account needed"}, nil
	}
	if domain == "" {
		if kind == "named" {
			return map[string]any{"ok": false, "errors": map[string]any{"domain": "Enter one of your Cloudflare zones"}}, nil
		}
		return map[string]any{"ok": true, "who": "Cloudflare", "detail": "Token saved · Quick Tunnels"}, nil
	}
	z, err := findZone(token, domain)
	if err != nil {
		return map[string]any{"ok": false, "errors": map[string]any{"domain": err.Error()}}, nil
	}
	if _, err := cf(token, "GET", "/accounts/"+z.AccID+"/tokens/verify", nil); err != nil {
		if _, err2 := cf(token, "GET", "/user/tokens/verify", nil); err2 != nil {
			return map[string]any{"ok": false, "errors": map[string]any{"api_token": err.Error()}}, nil
		}
	}
	if _, err := cf(token, "GET", "/accounts/"+z.AccID+"/cfd_tunnel?is_deleted=false&per_page=1", nil); err != nil {
		return map[string]any{"ok": false, "errors": map[string]any{"api_token": "The token can't manage tunnels: " + err.Error()}}, nil
	}
	return map[string]any{"ok": true, "who": z.AccName, "detail": "Zone " + z.Name + " · tunnels and DNS"}, nil
}

func handle(j job) (any, error) {
	switch j.Kind {
	case "settings.check":
		return check(j)
	case "share.preview":
		kind := firstNonEmpty(str(j.Values["kind"]), str(j.Settings["kind"]), "quick")
		name := strings.TrimPrefix(str(j.Target["name"]), "/")
		if kind == "named" && str(j.Settings["domain"]) != "" {
			return map[string]any{"url": fmt.Sprintf("https://%s-%d.%s", name, targetPort(j), str(j.Settings["domain"])), "note": "Your domain, through your Cloudflare account"}, nil
		}
		// Kiri greys out a choice whose preview says ok: false, with this note as the reason.
		if kind == "named" {
			return map[string]any{"ok": false, "note": "Set a domain in Cloudflare Tunnel's settings first"}, nil
		}
		return map[string]any{"url": "https://….trycloudflare.com", "note": "No account needed · a new address each time"}, nil
	case "share.open":
		return open(j)
	case "share.close":
		return closeShare(firstNonEmpty(strings.TrimPrefix(str(j.Target["name"]), "/"), str(j.Values["id"]), str(j.Values["container"])))
	case "share.list":
		return map[string]any{"tunnels": page()["blocks"]}, nil
	case "page":
		status()
		return page(), nil
	case "event":
		if j.Event == "container.stopped" || j.Event == "container.removed" {
			attrs, _ := j.Data["attributes"].(map[string]any)
			name := strings.TrimPrefix(firstNonEmpty(str(attrs["name"]), str(j.Data["name"])), "/")
			if tunnels[name] != nil {
				return closeShare(name)
			}
		}
		return map[string]any{}, nil
	case "action":
		switch {
		case strings.HasPrefix(j.Action, "stop:"):
			return closeShare(strings.TrimPrefix(j.Action, "stop:"))
		case strings.HasPrefix(j.Action, "share:") || j.Action == "tunnel-port" || j.Action == "quick-tunnel":
			if j.Action == "quick-tunnel" {
				if j.Values == nil {
					j.Values = map[string]any{}
				}
				j.Values["kind"] = "quick"
			}
			return open(j)
		}
	}
	return map[string]any{}, nil
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	host = &wire{in: sc}
	cleaned := false
	dispatch := func(raw []byte) {
		var j job
		if json.Unmarshal(raw, &j) != nil || j.ID == "" {
			return
		}
		if j.Kind == "hello" {
			host.send(map[string]any{"job": j.ID, "result": map[string]any{}})
			return
		}
		if !cleaned {
			cleaned = true
			cleanupLeftovers()
		}
		res, err := handle(j)
		if err != nil {
			host.send(map[string]any{"job": j.ID, "error": err.Error()})
			return
		}
		host.send(map[string]any{"job": j.ID, "result": res})
	}
	for {
		for len(host.queued) > 0 {
			raw := host.queued[0]
			host.queued = host.queued[1:]
			dispatch(raw)
		}
		if !sc.Scan() {
			break
		}
		dispatch(append([]byte(nil), sc.Bytes()...))
	}
	for _, t := range tunnels {
		stopCmd(t.cmd, t.done)
	}
}

// ---------- small helpers ----------

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		var i int
		fmt.Sscan(n, &i)
		return i
	}
	return 0
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	return ""
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func since(ts int64) string {
	d := time.Since(time.Unix(ts, 0)).Round(time.Minute)
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%d m", int(d.Minutes()))
	}
	return fmt.Sprintf("%d h %d m", int(d.Hours()), int(d.Minutes())%60)
}

package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The test program stands in for cloudflared when a test starts it as one.
func TestMain(m *testing.M) {
	switch os.Getenv("FAKE_CLOUDFLARED") {
	case "":
		os.Exit(m.Run())
	case "refused":
		fmt.Fprintln(os.Stderr, "2026-12-15T05:41:48Z INF Requesting new quick Tunnel on trycloudflare.com...")
		fmt.Fprintln(os.Stderr, "quick tunnel provisioning failed with status 429: [10000] Tunnelstore request failed")
	case "usage":
		fmt.Fprintln(os.Stderr, "Provided Tunnel token is not valid.\nSee 'cloudflared tunnel run --help'.")
	case "long line":
		fmt.Fprintln(os.Stderr, strings.Repeat("x", 200_000)+"\nthe real reason")
	}
	os.Exit(1)
}

// runFake runs the stand-in and gives the error of a tunnel that never came up.
func runFake(t *testing.T, how string) string {
	t.Helper()
	old := cloudflared
	cloudflared = os.Args[0]
	defer func() { cloudflared = old }()
	failed := make(chan error, 1)
	go func() {
		_, _, _, _, err := runConnector(nil, []string{"FAKE_CLOUDFLARED=" + how}, true, 10*time.Second)
		failed <- err
	}()
	select {
	case err := <-failed:
		if err == nil {
			t.Fatal("a tunnel that never came up gave no error")
		}
		return err.Error()
	case <-time.After(20 * time.Second):
		t.Fatal("runConnector never returned")
		return ""
	}
}

func TestALineTooLongToReadDoesNotHangTheShare(t *testing.T) {
	if got := runFake(t, "long line"); got != "cloudflared: the real reason" {
		t.Errorf("got %q", got)
	}
}

func TestAFailedShareSaysWhy(t *testing.T) {
	if got := runFake(t, "refused"); !strings.Contains(got, "too many requests") || utf8.RuneCountInString(got) > 120 {
		t.Errorf("got %q", got)
	}
	if got := runFake(t, "usage"); got != "cloudflared: Provided Tunnel token is not valid." {
		t.Errorf("got %q", got)
	}
}

const (
	tunID = "0a1b2c3d-1111-2222-3333-444455556666"
	recID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	accID = "cccccccccccccccccccccccccccccccc"
	host1 = "web-8080.example.com"
	note1 = "Kiri share of web:8080"
)

func record() map[string]any {
	return map[string]any{
		"id": recID, "type": "CNAME", "name": host1,
		"content": tunID + ".cfargotunnel.com", "comment": note1,
	}
}

func TestNoRecordMeansTheWayIsClear(t *testing.T) {
	if id, tun, ok := ownRecord(host1, note1, []any{}); !ok || id != "" || tun != "" {
		t.Fatalf("got %q %q %v", id, tun, ok)
	}
}

func TestItsOwnRecordIsRecognised(t *testing.T) {
	r := record()
	r["name"] = "WEB-8080.example.com"
	r["content"] = strings.ToUpper(tunID) + ".CFARGOTUNNEL.COM"
	id, tun, ok := ownRecord(host1, note1, []any{r})
	if !ok || id != recID || tun != tunID {
		t.Fatalf("got %q %q %v, want %q %q true", id, tun, ok, recID, tunID)
	}
}

func TestAnyOtherRecordIsNotOurs(t *testing.T) {
	cases := map[string]func(r map[string]any){
		"a hand-made record":       func(r map[string]any) { r["comment"] = "mine" },
		"another share's record":   func(r map[string]any) { r["comment"] = "Kiri share of web:9090" },
		"an A record":              func(r map[string]any) { r["type"] = "A" },
		"another host":             func(r map[string]any) { r["name"] = "other.example.com" },
		"not a tunnel":             func(r map[string]any) { r["content"] = "example.org" },
		"a path in the tunnel id":  func(r map[string]any) { r["content"] = "../../zones/x.cfargotunnel.com" },
		"a query in the tunnel id": func(r map[string]any) { r["content"] = tunID + "?x=1.cfargotunnel.com" },
		"no record id":             func(r map[string]any) { r["id"] = "" },
		"a path in the record id":  func(r map[string]any) { r["id"] = "../" + recID },
	}
	for name, change := range cases {
		r := record()
		change(r)
		if id, tun, ok := ownRecord(host1, note1, []any{r}); ok || id != "" || tun != "" {
			t.Errorf("%s: taken as ours (%q %q)", name, id, tun)
		}
	}
	for name, result := range map[string]any{
		"two records":   []any{record(), record()},
		"no list":       nil,
		"not a list":    "none",
		"not an object": []any{"x"},
	} {
		if _, _, ok := ownRecord(host1, note1, result); ok {
			t.Errorf("%s: taken as ours", name)
		}
	}
}

// fakeList answers the tunnel lookup with list and records the calls made.
func fakeList(t *testing.T, list any) *[]string {
	t.Helper()
	calls := []string{}
	old := cf
	cf = func(token, method, path string, body any) (map[string]any, error) {
		calls = append(calls, method+" "+path)
		return map[string]any{"result": list}, nil
	}
	t.Cleanup(func() { cf = old })
	return &calls
}

func tun(status string) map[string]any {
	return map[string]any{"id": tunID, "name": "kiri-web-8080", "status": status, "deleted_at": nil, "connections": []any{}}
}

func TestFindTunnelAsksByNameAndOnlyReads(t *testing.T) {
	calls := fakeList(t, []any{})
	id, busy, err := findTunnel("tok", accID, "kiri-web-8080", nil)
	if err != nil || id != "" || busy {
		t.Fatalf("got %q %v %v, want none", id, busy, err)
	}
	want := "GET /accounts/" + accID + "/cfd_tunnel?is_deleted=false&name=kiri-web-8080"
	if len(*calls) != 1 || (*calls)[0] != want {
		t.Fatalf("called %v, want %s", *calls, want)
	}
}

func TestAnIdleTunnelIsReused(t *testing.T) {
	for _, st := range []string{"inactive", "down"} {
		fakeList(t, []any{tun(st)})
		if id, busy, err := findTunnel("tok", accID, "kiri-web-8080", nil); err != nil || id != tunID || busy {
			t.Errorf("%s: got %q %v %v, want it free to reuse", st, id, busy, err)
		}
	}
}

const (
	myConn    = "11111111-aaaa-bbbb-cccc-000000000001"
	otherConn = "22222222-aaaa-bbbb-cccc-000000000002"
)

func conns(ids ...string) []any {
	out := []any{}
	for _, id := range ids {
		out = append(out, map[string]any{"client_id": id})
	}
	return out
}

func TestATunnelInUseIsBusy(t *testing.T) {
	mine := map[string][]string{tunID: {"33333333-aaaa-bbbb-cccc-000000000003", myConn}}
	with := func(status string, c []any) map[string]any {
		x := tun(status)
		x["connections"] = c
		return x
	}
	for name, x := range map[string]map[string]any{
		"another computer's connector":        with("healthy", conns(otherConn)),
		"ours and another computer's":         with("healthy", conns(myConn, otherConn)),
		"another's, though listed as down":    with("down", conns(otherConn)),
		"up with no connector listed":         with("healthy", conns()),
		"up with the connector list left out": with("healthy", nil),
		"degraded with no connector listed":   with("degraded", conns()),
		"a connector with no id":              with("healthy", []any{map[string]any{}}),
		"a connector entry that's no object":  with("healthy", []any{"x"}),
	} {
		fakeList(t, []any{x})
		if _, busy, err := findTunnel("tok", accID, "kiri-web-8080", mine); err != nil || !busy {
			t.Errorf("%s: busy %v err %v, want busy", name, busy, err)
		}
	}
	// With no connector of its own remembered, any connector is someone else's.
	fakeList(t, []any{with("healthy", conns(myConn))})
	if _, busy, err := findTunnel("tok", accID, "kiri-web-8080", nil); err != nil || !busy {
		t.Errorf("nothing remembered: busy %v err %v, want busy", busy, err)
	}
}

// Cloudflare lists a connector for a while after it stops: the plugin's own last
// one is no reason to refuse the next share.
func TestItsOwnStoppedConnectorIsNotBusy(t *testing.T) {
	mine := map[string][]string{tunID: {"33333333-aaaa-bbbb-cccc-000000000003", myConn}}
	for _, st := range []string{"healthy", "degraded", "down", "inactive"} {
		x := tun(st)
		x["connections"] = conns(myConn, myConn)
		fakeList(t, []any{x})
		if id, busy, err := findTunnel("tok", accID, "kiri-web-8080", mine); err != nil || busy || id != tunID {
			t.Errorf("%s: got %q busy %v err %v, want it free to reuse", st, id, busy, err)
		}
	}
}

func TestFindTunnelIgnoresOtherAndDeletedTunnels(t *testing.T) {
	other := tun("inactive")
	other["name"] = "kiri-web-80801"
	deleted := tun("inactive")
	deleted["deleted_at"] = "2026-12-01T10:00:00Z"
	fakeList(t, []any{other, deleted, "x"})
	if id, _, err := findTunnel("tok", accID, "kiri-web-8080", nil); err != nil || id != "" {
		t.Fatalf("got %q %v, want none", id, err)
	}
}

func TestFindTunnelRefusesWhatItCantRead(t *testing.T) {
	badID := tun("inactive")
	badID["id"] = "../x"
	notAList := tun("inactive")
	notAList["connections"] = "none"
	unknownBusy := tun("starting")
	unknownBusy["connections"] = []any{map[string]any{"client_id": "22222222-aaaa-bbbb-cccc-000000000002"}}
	for name, list := range map[string]any{
		"connections not a list":           []any{notAList},
		"an unknown status with others on": []any{unknownBusy},
		"no list":                          nil,
		"two of that name":                 []any{tun("inactive"), tun("inactive")},
		"an unknown status":                []any{tun("starting")},
		"no status":                        []any{map[string]any{"id": tunID, "name": "kiri-web-8080"}},
		"an id not its own":                []any{badID},
	} {
		fakeList(t, list)
		if id, busy, err := findTunnel("tok", accID, "kiri-web-8080", nil); err == nil || id != "" || busy {
			t.Errorf("%s: got %q %v %v, want an error", name, id, busy, err)
		}
	}
}

// Idle with the connector list left out: the status decides alone.
func TestAnIdleTunnelWithNoConnectorListIsFree(t *testing.T) {
	x := tun("down")
	delete(x, "connections")
	fakeList(t, []any{x})
	if id, busy, err := findTunnel("tok", accID, "kiri-web-8080", nil); err != nil || busy || id != tunID {
		t.Fatalf("got %q busy %v err %v, want it free", id, busy, err)
	}
}

func TestOwnConnectorMatchesAnyRemembered(t *testing.T) {
	mine := map[string][]string{tunID: {myConn, otherConn}}
	if !ownConnector(mine, tunID, strings.ToUpper(otherConn)) {
		t.Error("a remembered connector isn't taken as its own")
	}
	if ownConnector(mine, tunID, "") || ownConnector(mine, tunID, "44444444-aaaa-bbbb-cccc-000000000004") || ownConnector(mine, "another-tunnel", myConn) {
		t.Error("a connector it never ran is taken as its own")
	}
}

func TestWhyCloudflaredStopped(t *testing.T) {
	for last, want := range map[string]string{
		"quick tunnel provisioning failed with status 429: [10000] Tunnelstore request failed": "too many requests",
		"2026-12-15T05:41:54Z ERR Unauthorized: Invalid tunnel secret":                         "cloudflared: Unauthorized: Invalid tunnel secret",
		"":                        "see Activity",
		strings.Repeat("é", 5000): "…",
	} {
		if got := whyStopped(last).Error(); !strings.Contains(got, want) || utf8.RuneCountInString(got) > 320 {
			t.Errorf("%q: got %q, want it to say %q", last, got, want)
		}
	}
}

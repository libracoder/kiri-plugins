use kiri_plugin_sdk::{Job, Tile, block, export_plugin, host};
use serde_json::{Value, json};

fn tunnels() -> Vec<Value> {
    match host::store_get("tunnels") {
        Ok(Value::Array(arr)) => arr,
        _ => Vec::new(),
    }
}

fn preview_host(name: &str, settings: &Value) -> (String, &'static str) {
    let kind = settings["kind"].as_str().unwrap_or("quick");
    let domain = settings["domain"].as_str().unwrap_or("").trim();
    if kind == "named" && !domain.is_empty() {
        (format!("{name}.{domain}"), "Your Cloudflare domain")
    } else {
        (format!("{name}.trycloudflare.com"), "Quick Tunnel (ephemeral)")
    }
}

fn handle(job: Job) -> Result<Value, String> {
    let mut list = tunnels();
    match job.kind.as_str() {
        "settings.check" => {
            let kind = job.settings["kind"].as_str().unwrap_or("quick");
            let domain = job.settings["domain"].as_str().unwrap_or("").trim();
            if kind == "named" && domain.is_empty() {
                return Ok(json!({ "ok": false, "errors": { "domain": "Enter your Cloudflare zone domain for Named Tunnels." } }));
            }
            let detail = if kind == "named" { format!("Named ({domain})") } else { "Quick Tunnels ready".to_owned() };
            Ok(json!({ "ok": true, "who": "Cloudflare", "detail": detail }))
        }
        "share.preview" => {
            let name = job.target["name"].as_str().unwrap_or("service");
            let (host_name, note) = preview_host(name, &job.settings);
            Ok(json!({ "url": format!("https://{host_name}"), "note": note }))
        }
        "share.list" => Ok(json!({ "tunnels": list })),
        "share.close" => {
            let name = job.target["name"].as_str().unwrap_or("");
            list.retain(|t| t["container"].as_str() != Some(name));
            let _ = host::store_set("tunnels", Value::Array(list));
            let _ = host::call("tunnel.stop", json!({ "container": name }));
            Ok(json!({}))
        }
        "event" => {
            if matches!(job.event.as_str(), "container.stop" | "container.remove") {
                if let Some(name) = job.data["attributes"]["name"].as_str() {
                    let before = list.len();
                    list.retain(|t| t["container"].as_str() != Some(name));
                    if list.len() != before {
                        let _ = host::store_set("tunnels", Value::Array(list));
                    }
                }
            }
            Ok(json!({}))
        }
        "page" => {
            let mode = job.settings["kind"].as_str().unwrap_or("quick");
            let domain = job.settings["domain"].as_str().unwrap_or("").trim();
            let _ = host::set_status(
                &format!("{} tunnel{}", list.len(), if list.len() == 1 { "" } else { "s" }),
                "good",
                json!(list.iter().map(|t| json!({"text": format!("{} -> {}", t["host"].as_str().unwrap_or(""), t["target"].as_str().unwrap_or("")), "tone": "good"})).collect::<Vec<_>>()),
                json!([{"label": "Open in Share", "go": "view:share:cloudflare-tunnel"}]),
            );
            let _ = host::set_counts(json!({ "main": list.len() }));
            let rows: Vec<Value> = list.iter().map(|t| json!({
                "cells": [
                    {"text": t["host"].as_str().unwrap_or("")},
                    {"mono": t["target"].as_str().unwrap_or("")},
                    {"badge": t["status"].as_str().unwrap_or("live"), "tone": "good"}
                ]
            })).collect();
            let mode_label = if mode == "named" && !domain.is_empty() { format!("Named ({domain})") } else { "Quick (trycloudflare.com)".to_owned() };
            Ok(json!({
                "count": list.len(),
                "subtitle": mode_label,
                "blocks": [
                    block::h("Cloudflare Tunnels", Some("Active public routes")),
                    block::tiles(vec![
                        Tile { k: "Active Tunnels".into(), v: list.len().to_string(), sub: None, tone: Some("good".into()) },
                        Tile { k: "Default Mode".into(), v: if mode == "named" { "Named".into() } else { "Quick".into() }, sub: if domain.is_empty() { None } else { Some(domain.to_owned()) }, tone: None },
                    ]),
                    block::table(&["Hostname", "Local Target", "Status"], rows, &[2], Some("No tunnels yet. Share any running container with Cloudflare Tunnel from its Share column.")),
                    block::buttons(vec![
                        json!({"label": "New tunnel…", "go": "action:new-tunnel-modal", "primary": true})
                    ]),
                ]
            }))
        }
        "share.open" | "action" => {
            if job.action == "new-tunnel-modal" {
                return Ok(json!({
                    "modal": {
                        "title": "New Cloudflare Tunnel",
                        "subtitle": "Expose a local port through Cloudflare",
                        "blocks": [
                            block::form("create-tunnel", vec![
                                json!({"key": "host", "label": "Hostname", "help": "e.g. api.dev.acme.io", "type": "text", "value": "preview.trycloudflare.com"}),
                                json!({"key": "target", "label": "Local target", "help": "Host and port", "type": "text", "value": "localhost:3000"})
                            ], "Create tunnel")
                        ]
                    }
                }));
            }
            if job.action == "create-tunnel" {
                let host_name = job.values["host"].as_str().unwrap_or("preview.trycloudflare.com");
                let target = job.values["target"].as_str().unwrap_or("localhost:3000");
                list.push(json!({"container": target, "host": host_name, "target": target, "status": "live"}));
                let _ = host::store_set("tunnels", Value::Array(list));
                let _ = host::notify(&format!("Tunnel live: https://{host_name}"), "good", Some(("Open in Share", "view:share:cloudflare-tunnel")));
                return Ok(json!({ "toast": { "text": format!("Created tunnel {host_name}"), "tone": "good" }, "refresh": true }));
            }
            let name = job.target["name"].as_str().unwrap_or("service");
            let port = job.target["ports"]
                .as_array()
                .and_then(|arr| arr.iter().find_map(|p| p["private"].as_u64().filter(|&n| n > 0)))
                .unwrap_or(80);
            let (host_name, note) = preview_host(name, &job.settings);
            let url = format!("https://{host_name}");
            let _ = host::call("tunnel.start", json!({ "container": name, "port": port, "label": "Cloudflare", "url": url }));
            list.retain(|t| t["container"].as_str() != Some(name));
            list.push(json!({"container": name, "host": host_name, "target": format!("{name}:{port}"), "status": "live"}));
            let _ = host::store_set("tunnels", Value::Array(list));
            Ok(json!({
                "url": url,
                "id": name,
                "facts": [["Tunnel", note]],
                "toast": { "text": format!("Shared {name} at https://{host_name}"), "tone": "good" },
                "open": "view:share:cloudflare-tunnel"
            }))
        }
        _ => Ok(json!({})),
    }
}

export_plugin!(handle);

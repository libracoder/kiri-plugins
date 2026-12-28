# Kiri Plugins

Official plugins across the [Kiri](https://runkiri.com) ecosystem: **Kiri Runtime** (container runtime) and **Kiri Deck** (Kubernetes desktop app). Browse all signed `.kpkg` bundles in the [Plugin Directory](https://runkiri.com/plugins/).

## Kiri Runtime

WebAssembly and container plugins for [Kiri Runtime](https://runkiri.com/runtime/), built with [`kiri-plugin-sdk`](https://crates.io/crates/kiri-plugin-sdk).

| Plugin | Status | Category | Network | Description |
| --- | --- | --- | --- | --- |
| [`cloudflare-tunnel`](./cloudflare-tunnel) | **Shipped** · [v0.3.0](https://runkiri.com/plugins/) | Sharing | HTTPS | Publish container ports over a Cloudflare Tunnel from Kiri's Share menu. |
| [`container-radar`](./container-radar) | Not shipped yet | Observability | Offline | Live container overview, port exposure, and health inspection. |
| [`coolify-deploy`](./coolify-deploy) | Not shipped yet | Deploy | HTTPS | Deploy local Compose projects to your self-hosted Coolify instance. |
| [`hub-limit`](./hub-limit) | Not shipped yet | Policy | Offline | Pre-pull check warning on Docker Hub anonymous rate limits. |
| [`kafka-ui`](./kafka-ui) | Not shipped yet | Data & Queues | Offline | Inspect Kafka topics and consumer lag natively inside Kiri. |
| [`trivy-scan`](./trivy-scan) | Not shipped yet | Security | Offline | Scan local images for CVEs and warn before risky runs. |

## Kiri Deck

Manifest and WebAssembly plugins for [Kiri Deck](https://runkiri.com/deck/plugins/).

| Plugin | Status | Category | Network | Description |
| --- | --- | --- | --- | --- |
| [`deck/kiri-share`](./deck/kiri-share) | **Shipped** · [v1.0.0](https://runkiri.com/deck/plugins/) | Sharing | HTTPS | Adds the Connect column on Pods and Services and Share controls on port forwards via Kiri Cloud (`*.runkiri.cloud`). |

## Build & install locally (Kiri Runtime)

```sh
rustup target add wasm32-unknown-unknown
cd hub-limit
cargo build --target wasm32-unknown-unknown --release
cp target/wasm32-unknown-unknown/release/*.wasm plugin.wasm
kiri plugin install .
```

## Pack & sign a `.kpkg` bundle

```sh
kiri plugin keygen
kiri plugin pack ./hub-limit --key ~/.config/kiri/publisher.key
```

For Kiri Deck plugins (stored under `deck/`), pack and sign with `kiri-deck-core`:

```sh
cargo run -p kiri-deck-core --example pack_plugin -- ./deck/kiri-share ./kiri-share-1.0.0.kpkg ~/.config/kiri/publisher.key
```

Documentation: https://developer.runkiri.com/plugins/

## License

Apache-2.0. See [LICENSE](LICENSE). Product names and logos belong to their owners.

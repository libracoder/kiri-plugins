# Kiri Plugins

Official WebAssembly plugins for [Kiri](https://runkiri.com), built with [`kiri-plugin-sdk`](https://crates.io/crates/kiri-plugin-sdk).

| Plugin | Category | Network | Description |
| --- | --- | --- | --- |
| [`cloudflare-tunnel`](./cloudflare-tunnel) | Sharing | HTTPS | Publish container ports over a Cloudflare Tunnel from Kiri's Share menu. |
| [`container-radar`](./container-radar) | Observability | Offline | Live container overview, port exposure, and health inspection. |
| [`coolify-deploy`](./coolify-deploy) | Deploy | HTTPS | Deploy local Compose projects to your self-hosted Coolify instance. |
| [`hub-limit`](./hub-limit) | Policy | Offline | Pre-pull check warning on Docker Hub anonymous rate limits. |
| [`kafka-ui`](./kafka-ui) | Data & Queues | Offline | Inspect Kafka topics and consumer lag natively inside Kiri. |
| [`trivy-scan`](./trivy-scan) | Security | Offline | Scan local images for CVEs and warn before risky runs. |

## Build & install locally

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

Documentation: https://developer.runkiri.com/plugins/

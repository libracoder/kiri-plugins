# Kiri Share (Kiri Deck Plugin)

Official [Kiri Deck](https://runkiri.com/deck/plugins/) plugin that adds the **Connect** column to Pods and Services tables and public **Share** controls on running port forwards, exposing forwarded web ports over HTTPS via Kiri Cloud (`*.runkiri.cloud`).

Without this plugin installed (or while disabled), the **Connect** column is hidden while local port forwarding stays available via `Port Forward…` (`F`, right-click menu, Command Palette, and resource detail views).

## Install in Kiri Deck

1. Open **Settings -> Plugins** in Kiri Deck.
2. Under **Sharing**, click **Kiri Share** and press **Add to Kiri Deck** (downloads and verifies the Ed25519-signed `.kpkg` from `https://runkiri.com/deck/plugins/`).
3. Open **Kiri Share -> Settings** to verify your Kiri Share (`kiri share login`) status.

## Pack & sign locally

From the `kiri-deck` repository:

```sh
cargo run -p kiri-deck-core --example pack_plugin -- \
  /path/to/kiri-plugins/deck/kiri-share \
  ./kiri-share-1.0.0.kpkg \
  /path/to/kiri-publisher.key
```

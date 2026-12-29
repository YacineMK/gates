# gates

Small peer-to-peer file sharing over gRPC. A bootstrap server tells peers about
each other. Files go directly from peer to peer.

## Use

```sh
make build

# one machine runs the bootstrap server
./bin/bootstrap

# each peer shares a directory; -addr is the IP other peers can reach
./bin/peer -bootstrap 192.168.1.2:50051 -addr 192.168.1.5:9000 share ./files

# anyone can list and download
./bin/peer -bootstrap 192.168.1.2:50051 list
./bin/peer -bootstrap 192.168.1.2:50051 get <sha256> out.bin
```

Flags go before the command. Run `make` to see the development targets.

## Good to know

- Only files directly in the shared directory are shared, not subdirectories,
  symlinks or dotfiles. Changes show up within about 20 seconds.
- Peers disappear from the list about a minute after they stop.
- Downloads are checked against their SHA-256 hash.
- There is no login or encryption: everyone who can reach a peer can read what
  it shares. Use it on a network you trust.
- Peers behind NAT are not reachable from outside their network.

# gates

Share files directly between computers on your network. Big files are split into
pieces, downloaded from several peers at once, and continue where they stopped.

![Terminal: list the shared files, start a 1 GB download, stop it, run the same command to finish it, and check the result](docs/demo.gif)

## Try it

You need [Go](https://go.dev/dl/) 1.27 or later.

```sh
make build
./bin/bootstrap                      # terminal 1
./bin/peer share ./some-folder       # terminal 2
./bin/peer list                      # terminal 3
./bin/peer get <id> movie.mkv        # the id comes from the list
```

Stopped halfway? Run the same `get` again.

## Use it on several computers

```sh
# one computer runs the bootstrap server, here 192.168.1.2
./bin/bootstrap

# every computer that shares gives its own IP
./bin/peer -bootstrap 192.168.1.2:50051 -addr 192.168.1.5:9000 share ./some-folder

# anyone can list and download
./bin/peer -bootstrap 192.168.1.2:50051 list
./bin/peer -bootstrap 192.168.1.2:50051 get <id> movie.mkv
```

Flags go before the command. `./bin/peer -h` shows them all.

## How it works

![Peers tell the bootstrap server they are online, you ask it who is there, and the pieces come straight from the peers](docs/how-it-works.svg)

The bootstrap server only knows who is online. Files never pass through it.

![A file is split into 4 MB pieces, the pieces come from different peers, and a resumed download only gets the missing ones](docs/pieces.svg)

- The file id is a hash of the file size and all piece hashes, so it is not the
  same as `sha256sum`.
- Every piece is checked when it arrives. A peer that sends a bad piece, stops
  or goes silent is dropped, and another peer sends the piece.
- An unfinished download is kept as `.gates-<id>.part` next to the output file.
  Delete it if you do not want to continue.

## Good to know

- **No login or encryption.** Everyone who can reach a peer can read what it
  shares. Use it on a network you trust.
- Only files directly in the folder are shared, not subfolders, symlinks or
  dotfiles. Changes show up within about 20 seconds, big files
  once they are hashed.
- Peers disappear from the list about a minute after they stop.
- Peers behind NAT cannot be reached from outside their network.
- Files can be up to 500 GB.

## Development

Run `make` to see all targets. `make check` runs vet and the tests with the race
detector. `make proto` needs `protoc`.

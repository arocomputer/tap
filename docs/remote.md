# Remote

One machine can run the servers for others. Agents on every machine still run `tap` with its two
tools; tap sends their requests to the machine you selected. Servers, sign-ins and credentials stay
there.

## Share a machine's servers

On the machine that has the servers:

```sh
tap remote serve --addr 0.0.0.0:8443
```

```text
Serving this machine's servers to paired devices on https://HOST:8443
Certificate fingerprint, to compare on the device: 3f9a…
Pairing codes, good for one device each and 15 minutes:
  execution  …
  admin      …
```

It serves for as long as it runs. Without `--addr` it listens on `127.0.0.1:8443`, which only this
machine reaches: enough behind a tunnel or `tailscale serve --tcp`. While it runs, it is also the
[daemon](how-it-works.md#the-daemon) that agents on this machine use.

Start it again for new codes. Its identity and its paired devices are kept beside the config.

## Use it from another machine

```sh
tap remote pair home https://HOST:8443
```

tap shows the fingerprint of the certificate it was given. Compare it with the one on the other
machine, then type a code. From then on tap trusts exactly that certificate.

- With the **execution** code, the device can find and call tools.
- With the **admin** code and `--role admin`, it can also add, change and remove servers and sign in
  to them. That includes adding commands, which run on the other machine: treat an admin device as
  having a shell there.

Pairing also selects the remote. Choose between it and this machine's own servers with:

```sh
tap remote status              # which is in use, and whether it answers
tap remote off                 # this machine's own
tap remote use home
tap remote list
tap remote remove home         # forget it here
```

The two are not mixed: with a remote selected, agents see its servers only, and when it cannot be
reached they get an error. Running agents keep what they started with; new sessions follow the
change.

## Working with a remote

`tap list`, `search`, `call`, `add`, `remove`, `describe` and `auth` work with the selected remote.
Paths, commands and variables are those of that machine. `tap auth NAME` opens the browser here and
keeps the sign-in there. Settings, pins and `tap import` are this machine's.

When a server fails there, a device is told that it does, not why: the reason can name files and
commands on that machine. Run `tap list` there to see it.

## Take access away

On the machine that serves:

```sh
tap remote devices
tap remote revoke DEVICE
```

The next request of a revoked device is refused.

## Good to know

- Pass `--tls-cert FILE --tls-key FILE` to use your own certificate. Devices still trust exactly
  that certificate, so pair them again when you replace it.
- At most 64 agents on other machines can be connected at once.
- Paired devices are all you: they share the servers' sign-ins. See [Security](../SECURITY.md).
- tap 2 does not talk to tap 1. Update both machines; devices that are paired stay paired.
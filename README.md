# tempreader

RESTful API to read data from DS18B20 temperature sensors connected to a
Raspberry Pi (or any Linux machine with the 1-Wire bus).

## Hardware setup

Connect the DS18B20 data wire to GPIO4 (with a 4.7 kΩ pull-up resistor to
3.3 V) and enable the 1-Wire overlay in the boot `config.txt`:

```text
dtoverlay=w1-gpio,gpiopin=4
```

After a reboot, the sensor appears in `/sys/bus/w1/devices/28-*`.

## Installation

Download the `.deb` package for your architecture from the [GitHub
releases](https://github.com/jtyr/tempreader/releases) and install it. Use
`armhf` (ARMv6) for the Raspberry Pi Zero and 1:

```bash
apt install ./tempreader_2.0.0_linux_armv6.deb
```

The package installs the binary, the systemd service (enabled and started
automatically) and the configuration file `/etc/default/tempreader`.

Release archives with the static binaries are available for `amd64`, `arm64`
and `armv6` as well.

## Configuration

Every option can be set by a command line flag or by an environment variable
(in `/etc/default/tempreader` for the systemd service). Flags take
precedence.

| Flag       | Environment variable | Default               | Description                       |
| ---------- | -------------------- | --------------------- | --------------------------------- |
| `-addr`    | `TEMPREADER_ADDR`    | `0.0.0.0:8000`        | Port or ip:port for the server    |
| `-root`    | `TEMPREADER_ROOT`    | `/sys/bus/w1/devices` | Directory with the 1-Wire devices |
| `-debug`   | `TEMPREADER_DEBUG`   | `false`               | Show more verbose output          |
| `-version` |                      |                       | Show version and exit             |

## API

### v2

| Method | Path                  | Description                                |
| ------ | --------------------- | ------------------------------------------ |
| `GET`  | `/api/v2/info`        | Server version                             |
| `GET`  | `/api/v2/sensors`     | All sensors with their current readings    |
| `GET`  | `/api/v2/sensors/:id` | Current reading of one sensor              |

```bash
$ curl http://raspberrypi:8000/api/v2/sensors
{"sensors":[{"id":"28-0116213c40ee","temp":22.812,"time":"2026-12-16T22:24:44.563Z"}]}

$ curl http://raspberrypi:8000/api/v2/sensors/28-0116213c40ee
{"id":"28-0116213c40ee","temp":22.875,"time":"2026-12-16T22:24:45.120Z"}
```

Errors are returned with an appropriate HTTP status code (`400` for an
invalid sensor ID, `404` for an unknown sensor, `503` for a failed reading)
and a JSON body:

```json
{"error":"sensor not found"}
```

### v1

The v1 endpoints are kept for backward compatibility:

```bash
$ curl http://raspberrypi:8000/tempreader/api/v1.0/sensors
{"sensors":["28-0116213c40ee"]}

$ curl http://raspberrypi:8000/tempreader/api/v1.0/sensors/28-0116213c40ee
{"crc":true,"temp":22.875}
```

### Reading the sensor

The temperature is read from the kernel's `temperature` attribute, with a
fallback to parsing `w1_slave` on older kernels. A reading of exactly 85 °C
(the DS18B20 power-on reset value) is read again, and it is rejected if it is
far from the previous reading.

## Development

The common commands are available as [Task](https://taskfile.dev) targets:

```bash
task --list        # list all tasks
task test          # run the tests
task lint          # run golangci-lint
task run           # run the server locally with a fake sensor
task build:pi      # build the binary for the Raspberry Pi Zero
task snapshot      # build the release artifacts into dist/
task deploy        # install a snapshot deb on the Pi (PI_HOST=root@raspberrypi)
```

Install the [pre-commit](https://pre-commit.com) hooks, including the commit
message check:

```bash
pre-commit install
```

## Releasing

Commit messages follow [Conventional
Commits](https://www.conventionalcommits.org/). PRs are squash-merged, so the
PR title becomes the commit message and is validated in the PR checks. Each
merge to `master` calculates the next version from the commits since the last
tag (`fix:` bumps the patch, `feat:` the minor and `!` the major version),
tags it and publishes the release with [GoReleaser](https://goreleaser.com).
Commits like `docs:` or `chore:` don't produce a release.

[Dependabot](https://docs.github.com/en/code-security/dependabot) keeps the
GitHub Actions, the pre-commit hooks and the Go modules up to date. Minor and
patch updates of the Actions and the hooks are merged automatically once the
PR checks pass.

## License

MIT

## Author

Jiri Tyr

# tempreader

Temperature monitor for DS18B20 sensors connected to a Raspberry Pi (or any
Linux machine with the 1-Wire bus). It runs temperature profiles (e.g. making
yoghurt: heat the milk, hold it hot, cool it for the culture), shows the
progress in a web app, sends notifications to [ntfy](https://ntfy.sh) and
serves a REST API.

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
automatically), the configuration file `/etc/default/tempreader` and example
profiles in `/etc/tempreader/profiles`. The web app is then available at
`http://<hostname>:8000/`.

Release archives with the static binaries are available for `amd64`, `arm64`
and `armv6` as well.

## Configuration

Every option can be set by a command line flag or by an environment variable
(in `/etc/default/tempreader` for the systemd service). Flags take
precedence.

| Flag        | Environment variable    | Default                    | Description                                        |
| ----------- | ----------------------- | -------------------------- | -------------------------------------------------- |
| `-addr`     | `TEMPREADER_ADDR`       | `0.0.0.0:8000`             | Port or ip:port for the server                     |
| `-root`     | `TEMPREADER_ROOT`       | `/sys/bus/w1/devices`      | Directory with the 1-Wire devices                  |
| `-sensor`   | `TEMPREADER_SENSOR`     | first sensor               | Sensor used by the sessions                        |
| `-interval` | `TEMPREADER_INTERVAL`   | `1s`                       | How often the sensors are read                     |
| `-profiles` | `TEMPREADER_PROFILES`   | `/etc/tempreader/profiles` | Directory with the profiles                        |
| `-state`    | `TEMPREADER_STATE`      | `/var/lib/tempreader`      | Directory for the session state and history        |
| `-ambient`  | `TEMPREADER_AMBIENT`    | `21`                       | Ambient temperature for the first cooling estimate |
| `-url`      | `TEMPREADER_URL`        | `http://<hostname>:<port>` | Address of the web app used in the notifications   |
| `-ntfy-url` | `TEMPREADER_NTFY_URL`   |                            | ntfy topic URL, no notifications if empty          |
|             | `TEMPREADER_NTFY_TOKEN` |                            | ntfy access token                                  |
| `-debug`    | `TEMPREADER_DEBUG`      | `false`                    | Show more verbose output                           |
| `-version`  |                         |                            | Show version and exit                              |

Keep the ntfy token only in `/etc/default/tempreader`, which is readable by
root only.

## Profiles

A profile is a YAML file in the profiles directory. Its file name (without the
`.yaml` extension) is its ID. The files are read on every request, so a
changed profile is used by the next session without a restart. See the
[examples](contrib/profiles).

```yaml
name: Yoghurt
description: Heat the milk, hold it hot, then cool it for the culture.
stages:
  - name: Heat up
    type: reach
    target: 82
  - name: Hold
    type: hold
    min: 82
    max: 85
    duration: 30m
  - name: Cool down
    type: reach
    target: 45
    alerts:
      - at: 47
        message: Get the culture ready.
```

Stage types:

- `reach`: wait until the temperature reaches `target`. It heats or cools
  depending on the temperature at the start of the stage.
- `hold`: keep the temperature between `min` and `max` for `duration`. The
  timer starts once the temperature enters the band. It sends the "too cold"
  and "too hot" alerts automatically, unless the stage has its own `below` or
  `above` alert. `onExit` says what the timer does when the temperature
  leaves the band: `continue` (default), `pause` or `restart`.
  `notifyReturn: true` also notifies when the temperature is back in the band.
- `timer`: count down `duration` regardless of the temperature.

Optional stage fields:

- `hysteresis`: the tolerance of the thresholds in °C (default `0.2`). A
  `below` or `above` alert (and leaving the band) fires only when the
  temperature is past the threshold by more than the hysteresis, and it is
  re-armed when the temperature is back at the threshold.
- `advance: manual`: wait for a confirmation (the **Next stage** button)
  before the next stage.
- `alerts`: a list of alerts, each with exactly one of:
  - `at: X`: once, when the temperature reaches X.
  - `above: X` or `below: X`: when the temperature goes past X, again after it
    returned.
  - `remaining: 5m`: once, when the time is left in a `hold` or `timer` stage.

  An alert can have a `message`, a `priority` (`min`, `low`, `default`, `high`
  or `urgent`, `high` by default) and `repeat: 2m` to repeat it until it is
  acknowledged or its condition clears.

Each stage change and the finish are notified too. If the sensor stops
responding for 30 seconds during a session, an urgent alert is sent.

The session is saved in the state directory on every change, so it resumes
after a restart or a power cut. The readings of each session are kept in
`sessions/<id>.csv` (the last 30 sessions).

### Time estimates

Heating is estimated from the recent heating rate. Cooling follows Newton's
law of cooling: it starts with the `TEMPREADER_AMBIENT` temperature, and once
90 seconds of the cooling curve are measured, both the cooling rate and the
temperature the liquid cools down to (lower in a cold water bath) are fitted to
the measured curve.

## Web app

The web app at `/` shows the current temperature and stage, the countdown or
the time estimate, a chart of the session with the forecast to the expected
finish, the stages and the log. It can start a profile or a quick threshold
session, skip a stage, confirm a manual stage, acknowledge the repeating
alerts and stop the session. It works on desktop and phone and updates live.

## Notifications

Set `TEMPREADER_NTFY_URL` (e.g. `https://ntfy.sh/mytopic`) and optionally
`TEMPREADER_NTFY_TOKEN`. A notification opens the web app when tapped and has
the **Open** and **Stop** buttons, plus **Next stage** when a manual stage
waits and **Acknowledge** for a repeating alert (ntfy shows at most three
buttons). The buttons call the API directly, so they work only where the
phone can reach the Pi.

## API

### v2

| Method   | Path                      | Description                                                    |
| -------- | ------------------------- | -------------------------------------------------------------- |
| `GET`    | `/api/v2/info`            | Server version                                                 |
| `GET`    | `/api/v2/sensors`         | All sensors with their details and current readings            |
| `GET`    | `/api/v2/sensors/:id`     | Details and current reading of one sensor                      |
| `GET`    | `/api/v2/profiles`        | All profiles (invalid ones with the error)                     |
| `GET`    | `/api/v2/profiles/:id`    | One profile                                                    |
| `GET`    | `/api/v2/session`         | The session with the estimates and the log                     |
| `POST`   | `/api/v2/session`         | Start a session: `{"profile":"yoghurt"}` or `{"threshold":45}` |
| `DELETE` | `/api/v2/session`         | Stop the session                                               |
| `POST`   | `/api/v2/session/advance` | Confirm a manual stage or skip the current one                 |
| `POST`   | `/api/v2/session/ack`     | Acknowledge the repeating alerts                               |
| `GET`    | `/api/v2/session/history` | Readings of the session as `[ms, temp, stage]`                 |
| `GET`    | `/api/v2/events`          | Server-Sent Events: `state`, `point`, `log`, `reading`         |

```bash
$ curl http://raspberrypi:8000/api/v2/sensors
{"sensors":[{"id":"28-0116213c40ee","type":"DS18B20","interface":"1-Wire","range":[-55,125],"accuracy":0.5,"resolution":0.0625,"power":"external","temp":22.812,"time":"2026-12-16T22:24:44.563Z"}]}

$ curl http://raspberrypi:8000/api/v2/sensors/28-0116213c40ee
{"id":"28-0116213c40ee","type":"DS18B20","interface":"1-Wire","range":[-55,125],"accuracy":0.5,"resolution":0.0625,"power":"external","temp":22.875,"time":"2026-12-16T22:24:45.120Z"}
```

The sensor details are:

- `type`: the chip, given by the 1-Wire family code.
- `interface`: the bus the sensor is connected to.
- `range` and `accuracy`: the measurement range and the accuracy (±) in °C
  from the datasheet.
- `resolution`: the configured resolution in °C (0.0625 °C for 12 bits).
- `power`: `external`, or `parasitic` when the sensor is powered from the
  data line.

The `resolution` and `power` are read from the kernel driver and are missing
on old kernels.

Errors are returned with an appropriate HTTP status code (e.g. `400` for an
invalid request, `404` for an unknown sensor or profile, `409` when a session
is already running, `503` for a failed reading) and a JSON body:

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

The sensors are read once a second in the background, so the API serves the
latest reading without waiting for the slow 1-Wire bus. The temperature is
read from the kernel's `temperature` attribute, with a
fallback to parsing `w1_slave` on older kernels. A reading of exactly 85 °C
(the DS18B20 power-on reset value) is read again, and it is rejected if it is
far from the previous reading.

## Development

The common commands are available as [Task](https://taskfile.dev) targets:

```bash
task --list        # list all tasks
task test          # run the tests
task lint          # run golangci-lint
task run           # run the server locally with a fake sensor and the
                   # example profiles, change the temperature in
                   # .tmp/w1/28-0116213c40ee/temperature
task build:pi      # build the binary for the Raspberry Pi Zero
task snapshot      # build the release artifacts into dist/
task deploy        # install a snapshot deb on the Pi (PI_HOST=root@raspberrypi,
                   # can be set in .env)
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
merge to `main` calculates the next version from the commits since the last
tag (`fix:` bumps the patch, `feat:` the minor and `!` the major version),
tags it and publishes the release with [GoReleaser](https://goreleaser.com).
Commits like `docs:` or `chore:` don't produce a release.

[Dependabot](https://docs.github.com/en/code-security/dependabot) keeps the
GitHub Actions, the pre-commit hooks and the Go modules up to date. It groups
the minor and patch updates into one PR per ecosystem.

## License

MIT

## Author

Jiri Tyr

# boxtemp

Controls the case fans of a home server by temperature, and shows in plain words what sets their speed.

```
 BOXTEMP   box   LIVE                                                         up 13:28:04    17:50:51 UTC
 BOX  44° OK     CASE FANS  40%   1100 rpm   steady
 RTX 5070 Ti at 67° sets the fan speed
 WHAT SETS THE FAN SPEED ───────────────────────────────────────────────────── │ = fans start to speed up
 Box air       44°  ███████████████████████··│··············  starts 46°, full 62°   2° to spare
 CPU           60°  ███████████████████████···│·············  starts 65°, full 88°   5° to spare
 RTX 5070 Ti   67°  █████████████████████████│███···········  starts 60°, full 84°   ◀ wants 40%
 RAM G         58°  █████████████████████████·│·············  starts 60°, full 82°   2° to spare
```

One program, two parts:

- `boxtemp serve` is a systemd service. Every few seconds it reads the board (`ipmitool`), the CPU and the NVIDIA cards
  (`nvidia-smi`), asks each fan curve for a speed, and uses the highest.
- `boxtemp` is the live screen. It shows what the service measured and decided, so the two always agree. It also works from
  another computer.

**It is made for the Tyan S8030 board.** Other boards need their own fan command and sensor names in the settings. A wrong
command can stop your fans or worse, so start with `watch_only`.

## Install

Linux with systemd, `ipmitool`, and `nvidia-smi` if there is an NVIDIA card. As root:

```sh
curl -fsSLO https://github.com/cxfcxf/boxtemp/releases/latest/download/install.sh
sh install.sh
echo '{"watch_only": true}' > /etc/boxtemp.json   # first look, without touching the fans
systemctl enable --now boxtemp
boxtemp
```

When its decisions look right, stop any other fan control, remove `watch_only` and run `systemctl restart boxtemp`.
To update, run `install.sh` again and restart the service.

## Safety

- The fans speed up at once and slow down gently.
- A sensor past the board's own limit still counts.
- If the sensors stop answering, the fans go to 80%.
- When the service stops, crashes or hangs, the fans go to 60%, and systemd starts it again.
- Open `http://SERVER:9177` in a browser for a live web page. It is part of the program, loads nothing from the internet and shows the same readings as the screen. `/text` is the plain text screen and `/state` is the JSON.
- The status page only reads. No request can change a fan. It has no password, so by default only the server itself can open it.

## Settings

`/etc/boxtemp.json` is optional and only needs what differs from the defaults. `boxtemp config` prints everything.

```json
{
  "listen": ":9177",
  "curves": {
    "gpu": [{"temp": 60, "duty": 30}, {"temp": 75, "duty": 60}, {"temp": 84, "duty": 100}]
  }
}
```

- `listen`: `:9177` lets every computer that can reach the server see the temperatures. Then use
  `boxtemp -addr SERVER:9177`, open `http://SERVER:9177` in a browser, or `curl SERVER:9177` for one plain text screen.
- `curves`: `inlet` (air at the board), `cpu`, `gpu` and `dimm` (RAM). Straight lines between the points.
- `fan_info`: where the fans are, for the drawing on the web page. `place` is `front`, `top`, `top-rear` or `rear`, and `count` is
  how many fans share the connector. `out` marks a fan that blows air out: `"fan_info": {"SYS_FAN_1": {"name": "Top fan", "place": "top", "out": true}, "SYS_FAN_3": {"name": "Front pair", "place": "front", "count": 2}}`
  Fans in the same place are drawn in the order of `case_fans`, from the top down.
- `cpu_fan_curve`: for the CPU cooler, which follows the CPU alone.

The live screen opens as a drawing of the box. `b` switches to the numbers and back, Space pauses, `r` resets the highest values, `q` quits.

## Build

```sh
CGO_ENABLED=0 go build .
go test ./...
```

A pushed tag like `v0.1.0` builds and publishes a release.

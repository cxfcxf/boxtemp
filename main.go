// boxtemp controls the case fans of a server by temperature and shows what sets their speed.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"golang.org/x/term"
)

var version = "dev" // set by the release build

const usage = `boxtemp            show the live screen
boxtemp serve      control the fans (the systemd service)
boxtemp exit-fans  set the safe speed for a stopped service
boxtemp config     print the settings in use
boxtemp version

Screen options:
  -addr HOST:PORT  service to show (default 127.0.0.1:9177, or $BOXTEMP_ADDR)
  -once            print one plain text screen and exit
  -width N         width for -once (default 106)

serve, exit-fans and config read -config FILE (default /etc/boxtemp.json).
`

func main() {
	log.SetFlags(0)
	args := os.Args[1:]
	cmd := ""
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("boxtemp", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	var err error
	switch cmd {
	case "":
		def := os.Getenv("BOXTEMP_ADDR")
		if def == "" {
			def = "127.0.0.1:9177"
		}
		addr, once, width := fs.String("addr", def, ""), fs.Bool("once", false, ""), fs.Int("width", 106, "")
		fs.Parse(args)
		if *once || !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
			var st State
			if st, err = fetch(*addr); err == nil {
				h := 35
				if *width < 75 {
					h = 28
				}
				fmt.Print(plain(st, max(39, min(240, *width)), h))
			}
		} else {
			err = watch(*addr)
		}
	case "serve", "exit-fans", "config":
		path := fs.String("config", "/etc/boxtemp.json", "")
		fs.Parse(args)
		cfg, cfgErr := loadConfig(*path)
		switch {
		case cmd == "exit-fans": // must work even with a broken file: loadConfig then returns the defaults
			err = exitFans(cfg)
		case cfgErr != nil:
			err = cfgErr
		case cmd == "serve":
			err = serve(cfg)
		default:
			b, _ := json.MarshalIndent(cfg, "", "  ")
			fmt.Println(string(b))
		}
	case "version":
		fmt.Println(version)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Fatal("boxtemp: ", err)
	}
}

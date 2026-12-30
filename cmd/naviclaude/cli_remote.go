package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/thbits/naviClaude/internal/remote"
)

// remoteControl is the phone connection as the command uses it.
type remoteControl interface {
	Status(context.Context) remote.Status
	Up(context.Context, func(string)) (remote.Status, error)
	UpNewAddress(context.Context, func(string)) (remote.Status, error)
	UpNewName(context.Context, func(string)) (remote.Status, error)
	Stop(context.Context) error
	Link(remote.Status) (string, error)
	Check(context.Context) remote.Check
	Access() (remote.Access, error)
	Answer(id string, yes bool) error
	SignOut(id string) error
}

// runRemote handles "remote [status|check|start|stop]": the phone connection, for scripts.
func runRemote(args []string) int {
	mgr, err := remote.Default()
	if err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude remote:", err)
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return remoteMain(ctx, args, mgr, os.Stdout, os.Stderr)
}

func remoteMain(ctx context.Context, args []string, api remoteControl, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("remote", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: naviclaude remote [status|check|start|stop|devices|allow NUMBER|remove DEVICE|remove all] [--link] [--new-address] [--new-name]")
		fmt.Fprintln(stderr, "  status  say whether a phone can reach naviClaude; exit 0 only when it can")
		fmt.Fprintln(stderr, "  check   try the public address from here, and say which part fails; exit 0 when it answers")
		fmt.Fprintln(stderr, "  start   open the tunnel and print its address; interrupted, it stops what it started")
		fmt.Fprintln(stderr, "  stop    close the tunnel and stop the web server")
		fmt.Fprintln(stderr, "  devices list the devices that can sign in, and those that ask to")
		fmt.Fprintln(stderr, "  allow   let in the asking device that shows this number")
		fmt.Fprintln(stderr, "  remove  sign a device out, by its id in the list, or all of them")
		fmt.Fprintln(stderr, "  --link  with start: print a link that adds one device, once, within ten minutes")
		fmt.Fprintln(stderr, "  --new-address  with start: when the address the phones know cannot be kept, take a new one")
		fmt.Fprintln(stderr, "  --new-name     with start: give the address a new name; every phone has to scan again")
	}
	link := fs.Bool("link", false, "with start: print the sign-in link instead of the address")
	newAddress := fs.Bool("new-address", false, "with start: take a new address when the old one cannot be kept")
	newName := fs.Bool("new-name", false, "with start: give the address a new name")
	action := "status"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		action, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return exitUsage
	}
	want := 0
	if action == "allow" || action == "remove" {
		want = 1
	}
	if fs.NArg() != want || ((*link || *newAddress || *newName) && action != "start") || (*newAddress && *newName) {
		fs.Usage()
		return exitUsage
	}
	switch action {
	case "status":
		s := api.Status(ctx)
		if s.Problem != "" {
			fmt.Fprintln(stderr, "naviclaude remote:", s.Problem)
		}
		switch {
		case s.Health == remote.Open:
			fmt.Fprintln(stdout, "open", s.Address)
			if s.Note != "" {
				fmt.Fprintln(stderr, s.Note)
			}
			return 0
		case s.Health == remote.Down:
			server := "answers"
			if !s.Server {
				server = "does not answer"
			}
			fmt.Fprintf(stdout, "down: the web server %s; tunnel: %s\n", server, orNone(s.Tunnel))
		case s.Foreign:
			// Not ours to end, and not to be passed over as closed.
			fmt.Fprintf(stdout, "an OpenTunnel service started outside naviClaude runs (%s); naviClaude serves nothing through it. %s\n", orNone(s.Tunnel), foreignHint)
		case s.Missing:
			fmt.Fprintln(stdout, "closed: OpenTunnel is not installed ("+remote.InstallHint+")")
		default:
			fmt.Fprintln(stdout, "closed")
		}
		return 1
	case "devices", "allow", "remove":
		if err := remoteAccess(action, fs.Arg(0), api, stdout); err != nil {
			fmt.Fprintln(stderr, "naviclaude remote:", err)
			return 1
		}
		return 0
	case "check":
		c := api.Check(ctx)
		fmt.Fprintln(stdout, c.Line)
		if c.OK {
			return 0
		}
		return 1
	case "start":
		open := api.Up
		if *newAddress {
			open = api.UpNewAddress
		}
		if *newName {
			open = api.UpNewName
		}
		s, err := open(ctx, func(step string) { fmt.Fprintln(stderr, step+"…") })
		var change *remote.AddressChange
		if errors.As(err, &change) {
			// Nothing was opened: a script must not hand the phones a new address by itself.
			fmt.Fprintln(stderr, "naviclaude remote: not opened.", change.Reason+".")
			fmt.Fprintln(stderr, change.Advice, "To go on with a new address: naviclaude remote start --new-address")
			return 1
		}
		if errors.Is(err, remote.ErrNoTunnel) {
			fmt.Fprintln(stderr, "naviclaude remote: OpenTunnel is not installed. Install it with: "+remote.InstallHint)
			return 1
		}
		if err != nil {
			fmt.Fprintln(stderr, "naviclaude remote:", err)
			var fail *remote.Failure
			if errors.As(err, &fail) && fail.Advice != "" {
				fmt.Fprintln(stderr, fail.Advice)
			}
			return 1
		}
		out := s.Address
		if *link {
			if out, err = api.Link(s); err != nil {
				fmt.Fprintln(stderr, "naviclaude remote:", err)
				return 1
			}
		}
		fmt.Fprintln(stdout, out)
		if s.Note != "" {
			fmt.Fprintln(stderr, s.Note)
		}
		return 0
	case "stop":
		// Stopped before anything is asked: an interrupt must not find it still open.
		if err := api.Stop(ctx); err != nil {
			fmt.Fprintln(stderr, "naviclaude remote:", err)
			return 1
		}
		if s := api.Status(ctx); s.Foreign {
			fmt.Fprintf(stdout, "stopped the web server and took its route out; an OpenTunnel service started outside naviClaude still runs (%s). %s\n", orNone(s.Tunnel), foreignHint)
			return 0
		}
		fmt.Fprintln(stdout, "closed")
		return 0
	}
	fs.Usage()
	return exitUsage
}

// remoteAccess lists, lets in and signs out devices.
func remoteAccess(action, arg string, api remoteControl, stdout io.Writer) error {
	a, err := api.Access()
	if err != nil {
		return err
	}
	const short = 8 // enough of an id to name a device
	switch action {
	case "allow":
		for _, v := range a.Asking {
			if v.Number == arg {
				if err := api.Answer(v.ID, true); err != nil {
					return err
				}
				fmt.Fprintln(stdout, "allowed", v.Name)
				return nil
			}
		}
		return errors.New("no device shows that number")
	case "remove":
		if arg == "all" {
			if err := api.SignOut(""); err != nil {
				return err
			}
			fmt.Fprintln(stdout, "signed out every device")
			return nil
		}
		for _, v := range a.Devices {
			if len(arg) >= short && strings.HasPrefix(v.ID, arg) {
				if err := api.SignOut(v.ID); err != nil {
					return err
				}
				fmt.Fprintln(stdout, "signed out", v.Name)
				return nil
			}
		}
		return errors.New("no such device: see naviclaude remote devices")
	}
	for _, v := range a.Devices {
		lock := ""
		if v.Lock == nil {
			lock = ", no screen lock check"
		}
		fmt.Fprintf(stdout, "%s  %s  last used %s%s\n", v.ID[:min(short, len(v.ID))], v.Name, v.Seen.Local().Format("2006-01-02 15:04"), lock)
	}
	for _, v := range a.Asking {
		fmt.Fprintf(stdout, "asks: %s, showing %s\n", v.Name, v.Number)
	}
	if len(a.Devices)+len(a.Asking) == 0 {
		fmt.Fprintln(stdout, "no device can sign in")
	}
	return nil
}

const foreignHint = "End it with: opentunnel --profile " + remote.Profile + " down"

func orNone(s string) string {
	if s == "" {
		return "not asked"
	}
	return s
}

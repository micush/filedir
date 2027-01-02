// filedir-sync keeps folders on this computer the same as filedir folders.  This is the plain command; the native
// interfaces use the same engine.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"filedir/client/engine"
)

const usage = `filedir-sync [--dir DIR] COMMAND
  login --server https://HOST --user NAME [--insecure]   sign in (the password is read from standard input)
  login --server URL --user name@example.com            single sign-on, through the browser
  folders                                               list the server's folders
  add --folder ID [--sub PATH] --local DIR              sync a folder, or a subfolder of it, to DIR
       [--exclude "PATTERN, …"]                           leaving these out
  exclude --local DIR [--exclude "PATTERN, …"]          change what is left out of DIR; none: nothing
  remove --local DIR                                    stop syncing DIR (nothing is deleted)
  sync                                                  one pass over every folder
  watch [--every 30s]                                   keep syncing
  logout                                                take the sign-in back
  version                                               which release this is
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "filedir-sync:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	def, _ := engine.DefaultDir()
	top := flag.NewFlagSet("filedir-sync", flag.ContinueOnError)
	dir := top.String("dir", def, "where the client keeps its settings")
	top.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	if err := top.Parse(args); err != nil {
		return err
	}
	if top.NArg() == 0 {
		top.Usage()
		return errors.New("no command")
	}
	if top.Arg(0) == "version" {
		fmt.Println("filedir-sync " + engine.Version)
		return nil
	}
	cfg, err := engine.LoadConfig(*dir)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet(top.Arg(0), flag.ContinueOnError)
	server := fs.String("server", cfg.Server, "server address")
	user := fs.String("user", cfg.User, "user name")
	insecure := fs.Bool("insecure", false, "do not check the server's certificate")
	folder := fs.String("folder", "", "folder id")
	sub := fs.String("sub", "", "subfolder")
	dest := fs.String("local", "", "directory on this computer")
	exclude := fs.String("exclude", "", "patterns to leave out, with commas between them")
	every := fs.Duration("every", 30*time.Second, "time between passes")
	if err := fs.Parse(top.Args()[1:]); err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	line := func(prompt string) string {
		fmt.Fprint(os.Stderr, prompt)
		s, _ := in.ReadString('\n')
		return strings.TrimRight(s, "\r\n")
	}
	switch top.Arg(0) {
	case "login":
		if *server == "" || *user == "" {
			return errors.New("login needs --server and --user")
		}
		if *server, err = engine.ServerURL(*server); err != nil {
			return err
		}
		opt := engine.TLSOptions{Insecure: *insecure}
		if *insecure {
			fmt.Fprintln(os.Stderr, "Warning: the certificate is not checked. Whoever can intercept the connection can read your password.")
		}
		if !*insecure {
			pin, trusted, err := engine.ServerCert(ctx, *server)
			if err != nil {
				return err
			}
			if !trusted {
				if cfg.TLS.Pin == pin && cfg.Server == *server {
					opt.Pin = pin
				} else {
					fmt.Fprintf(os.Stderr, "The server's certificate is not signed by an authority this computer knows.\nSHA-256: %s\nCompare it with the one filedir shows before you accept it.\n", pin)
					if line("Trust this certificate? [y/N] ") != "y" {
						return errors.New("not accepted")
					}
					opt.Pin = pin
				}
			}
		}
		if cfg.Server != "" && cfg.Server != *server && len(cfg.Pairs) > 0 {
			return errors.New("folders of another server are set up; remove them first")
		}
		cfg.Server, cfg.User, cfg.TLS = *server, *user, opt
		host, _ := os.Hostname()
		if strings.ContainsRune(*user, '@') {
			client := cfg.Client()
			wait, stop := context.WithTimeout(ctx, 5*time.Minute)
			defer stop()
			name, ro, err := client.SignInBrowser(wait, host, func(address string) error {
				fmt.Println("Sign in at this address, in a browser on this computer:\n\n  " + address + "\n")
				engine.OpenBrowser(address) // the address is shown in case this does nothing
				return nil
			})
			if err != nil {
				return err
			}
			cfg.User = name
			if ro {
				fmt.Println("Signed in as " + name + ". This account can only read.")
			} else {
				fmt.Println("Signed in as " + name + ".")
			}
			return cfg.Save()
		}
		echo(false) // Windows has no stty: the password shows there as it is typed
		password := line("Password: ")
		echo(true)
		fmt.Fprintln(os.Stderr)
		client := cfg.Client()
		ro, err := client.SignIn(ctx, *user, password, host)
		if err != nil {
			return err
		}
		if d := client.Recheck(); d > 0 {
			fmt.Printf("This sign-in lasts %v: the server has no directory service account. The app signs in again by itself; this command does not.\n", d)
		}
		if ro {
			fmt.Println("Signed in. This account can only read.")
		} else {
			fmt.Println("Signed in.")
		}
		return cfg.Save()
	case "logout":
		err := cfg.Client().SignOut(ctx)
		cfg.InKeyring = false // the command cannot reach the keyring; what is left there no longer works
		if serr := cfg.Forget(); err == nil {
			err = serr
		}
		return err
	case "folders":
		list, _, err := cfg.Client().Folders(ctx)
		for _, f := range list {
			fmt.Println(f.ID)
		}
		return err
	case "add":
		if *folder == "" || *dest == "" {
			return errors.New("add needs --folder and --local")
		}
		abs, err := filepath.Abs(*dest)
		if err != nil {
			return err
		}
		for _, p := range cfg.Pairs {
			if within(abs, p.Local) || within(p.Local, abs) {
				return fmt.Errorf("%s is already synced", p.Local)
			}
		}
		if err := engine.CheckPatterns(*exclude); err != nil {
			return err
		}
		if err := engine.Setup(abs); err != nil {
			return err
		}
		pair := engine.Pair{Folder: *folder, Sub: strings.Trim(*sub, "/"), Local: abs, Exclude: strings.Join(engine.Patterns(*exclude), ", ")}
		if *folder == engine.PrivateID { // it is this account's, and is never synced for another
			list, _, err := cfg.Client().Folders(ctx)
			if err != nil {
				return err
			}
			if f, ok := engine.Private(list); ok {
				pair.Owner = f.Owner
			}
		}
		cfg.Pairs = append(cfg.Pairs, pair)
		return cfg.Save()
	case "exclude":
		if err := engine.CheckPatterns(*exclude); err != nil {
			return err
		}
		abs, _ := filepath.Abs(*dest)
		for i := range cfg.Pairs {
			if cfg.Pairs[i].Local == abs {
				cfg.Pairs[i].Exclude = strings.Join(engine.Patterns(*exclude), ", ")
				return cfg.Save()
			}
		}
		return errors.New("that directory is not synced")
	case "remove":
		abs, _ := filepath.Abs(*dest)
		for i, p := range cfg.Pairs {
			if p.Local == abs {
				engine.ForgetState(cfg.StateFile(p))
				cfg.Pairs = append(cfg.Pairs[:i], cfg.Pairs[i+1:]...)
				return cfg.Save()
			}
		}
		return errors.New("that directory is not synced")
	case "sync", "watch":
		unlock, err := engine.Lock(*dir)
		if err != nil {
			return err
		}
		defer unlock()
		if cfg.Token == "" && cfg.InKeyring {
			return errors.New("the app keeps this sign-in in the keyring; use the app, or sign in again (login)")
		}
		if cfg.Token == "" {
			return errors.New("sign in first (login)")
		}
		client := cfg.Client()
		host, _ := os.Hostname()
		quiet := map[engine.Pair]*engine.Quiet{} // what each folder's last pass left, for watch
		if list, _, err := client.Folders(ctx); err == nil {
			if f, ok := engine.Private(list); ok && cfg.Adopt(f.Owner) {
				if err := cfg.Save(); err != nil {
					return err
				}
			}
		}
		for {
			var failed error
			var took time.Duration
			for _, p := range cfg.Pairs {
				s := &engine.Syncer{Client: client, Pair: p, StateFile: cfg.StateFile(p), Name: host, Parallel: cfg.Transfers(), Follow: cfg.Follows()}
				if top.Arg(0) == "watch" {
					if quiet[p] == nil {
						quiet[p] = &engine.Quiet{}
					}
					s.Quiet = quiet[p]
				}
				res, err := s.Run(ctx)
				report(p, res)
				if s.Quiet != nil {
					took += s.Quiet.Took
				}
				if err != nil {
					fmt.Fprintf(os.Stderr, "%s: %v\n", p.Local, err)
					failed = errors.New("not everything was synced")
					if errors.Is(err, engine.ErrSignIn) {
						return err
					}
				}
			}
			if top.Arg(0) == "sync" {
				return failed
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(engine.Wait(max(*every, 5*time.Second), took)):
			}
		}
	}
	top.Usage()
	return fmt.Errorf("unknown command %q", top.Arg(0))
}

func echo(on bool) {
	arg := "-echo"
	if on {
		arg = "echo"
	}
	cmd := exec.Command("stty", arg)
	cmd.Stdin = os.Stdin
	cmd.Run()
}

func within(a, b string) bool {
	rel, err := filepath.Rel(b, a)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func report(p engine.Pair, r engine.Result) {
	if r.Up+r.Down+r.DeletedHere+r.DeletedThere+r.Renamed > 0 {
		fmt.Printf("%s: %d sent, %d received, %d deleted here, %d deleted on the server, %d renamed\n", p.Local, r.Up, r.Down, r.DeletedHere, r.DeletedThere, r.Renamed)
	}
	for _, n := range r.Conflicts {
		fmt.Printf("%s: changed on both sides, your version kept as %s\n", p.Local, n)
	}
	for _, n := range r.Skipped {
		fmt.Printf("%s: skipped %s\n", p.Local, n)
	}
}

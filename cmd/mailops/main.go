package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/app"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/registry"
	"github.com/cyljacky02/fumeki/internal/web"
)

var version string

type Config struct {
	Tenant     string `json:"tenant"`
	ClientID   string `json:"client_id"`
	CodexPath  string `json:"codex_path"`
	CodexHome  string `json:"codex_home"`
	RunnerUID  int    `json:"runner_uid"`
	RunnerUser string `json:"runner_user"`
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"serve"}
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprintln(out, "mailops serve|setup|doctor [-data-dir PATH]")
		return err
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	defaultDir, err := dataDir()
	if err != nil {
		return err
	}
	directory := fs.String("data-dir", defaultDir, "protected local data directory")
	var tenant, client, registryPath, codexPath, codexHome, runnerUser *string
	var runnerUID *int
	var reauth *bool
	var port *int
	var preflight *bool
	switch args[0] {
	case "serve":
		port = fs.Int("port", 10971, "loopback HTTP port (0 chooses an available port)")
	case "setup":
		tenant = fs.String("tenant", "", "authorized Entra tenant ID (or organizations)")
		client = fs.String("client-id", "", "tenant-approved Entra public application client ID")
		registryPath = fs.String("registry", "", "System Registry JSON file")
		codexPath = fs.String("codex-path", "", "absolute path to installed Codex CLI")
		codexHome = fs.String("codex-home", "", "dedicated CODEX_HOME owned by the runner account")
		runnerUser = fs.String("runner-user", "", "distinct local runner account, used with non-interactive sudo")
		runnerUID = fs.Int("runner-uid", -1, "Unix UID of the distinct runner account")
		reauth = fs.Bool("reauth", false, "start a fresh delegated Graph login")
	case "doctor":
		preflight = fs.Bool("codex-preflight", false, "also run one synthetic classification through the real Codex runner (no mail is read or sent)")
	default:
		return errors.New("use mailops serve, setup, or doctor")
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	db, err := app.Open(ctx, *directory)
	if err != nil {
		return err
	}
	defer db.Close()
	cfg, err := readConfig(db.Dir)
	if err != nil {
		return err
	}
	if args[0] == "setup" {
		current := bufio.NewReader(in)
		cfg.Tenant, err = prompt(current, out, "Tenant ID", first(*tenant, cfg.Tenant), *tenant != "")
		if err != nil {
			return err
		}
		cfg.ClientID, err = prompt(current, out, "Authorized public Graph client ID", first(*client, cfg.ClientID), *client != "")
		if err != nil {
			return err
		}
		if *codexPath != "" {
			cfg.CodexPath = *codexPath
		}
		if *codexHome != "" {
			cfg.CodexHome = *codexHome
		}
		if *runnerUser != "" {
			cfg.RunnerUser = *runnerUser
		}
		if *runnerUID >= 0 {
			cfg.RunnerUID = *runnerUID
		}
		auth, err := mailsync.NewDeviceAuth(cfg.Tenant, cfg.ClientID)
		if err != nil {
			return err
		}
		if err := writeConfig(db.Dir, cfg); err != nil {
			return err
		}
		a := app.New(db, mailsync.NewGraph(auth, nil), auth, cfg.runner(db.Dir), buildVersion())
		return setup(ctx, current, out, a, *registryPath, *reauth)
	}
	var auth *mailsync.DeviceAuth
	if cfg.ClientID != "" {
		auth, err = mailsync.NewDeviceAuth(cfg.Tenant, cfg.ClientID)
		if err != nil {
			return err
		}
	}
	var tokens mailsync.TokenSource
	if auth != nil {
		tokens = auth
	}
	a := app.New(db, mailsync.NewGraph(tokens, nil), auth, cfg.runner(db.Dir), buildVersion())
	if args[0] == "doctor" {
		if err := doctor(ctx, out, a); err != nil || !*preflight {
			return err
		}
		result, err := a.Decision.Preflight(ctx, access.Operator())
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"codex_preflight": result})
	}
	return serve(ctx, out, a, *port)
}

func serve(ctx context.Context, out io.Writer, a *app.App, port int) error {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer listener.Close()
	handler, err := web.New(a.DB, listener.Addr().String())
	if err != nil {
		return err
	}
	handler.Assets(web.Embedded())
	a.Routes(handler)
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: 30 * time.Second}
	fmt.Fprintf(out, "MailOps http://%s\nLocal sign-in key (keep in this terminal) %s\n", listener.Addr(), handler.LoginKey())
	workerCtx, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()
	workerResult := make(chan error, 1)
	serverResult := make(chan error, 1)
	go func() { workerResult <- a.Workers(workerCtx) }()
	go func() { serverResult <- srv.Serve(listener) }()
	var runErr error
	workerStopped := false
	select {
	case <-ctx.Done():
	case err := <-serverResult:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = err
		}
	case err := <-workerResult:
		workerStopped = true
		if ctx.Err() == nil {
			runErr = fmt.Errorf("worker stopped: %w", err)
		}
	}
	cancelWorkers()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
	}
	if !workerStopped {
		select {
		case <-workerResult:
		case <-shutdownCtx.Done():
			return errors.Join(runErr, errors.New("worker shutdown deadline exceeded"))
		}
	}
	return runErr
}

func doctor(ctx context.Context, out io.Writer, a *app.App) error {
	p, err := a.Doctor(ctx, access.Operator())
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(p)
}

func setup(ctx context.Context, in *bufio.Reader, out io.Writer, a *app.App, registryPath string, reauth bool) error {
	actor := access.Operator()
	var errs []error
	if _, err := a.GraphAuth.Status(ctx); reauth || err != nil {
		err = a.Mail.Login(ctx, actor, a.GraphAuth, func(p mailsync.DevicePrompt) {
			fmt.Fprintf(out, "Open %s and enter %s within %.0f minutes.\n", p.VerificationURI, p.UserCode, p.ExpiresIn.Minutes())
		})
		if err != nil {
			fmt.Fprintf(out, "Graph BLOCKED. %s\n", err)
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		if err := chooseScope(ctx, in, out, a, actor); err != nil {
			errs = append(errs, err)
		}
	}
	if registryPath == "" {
		var err error
		registryPath, err = prompt(in, out, "System Registry JSON file (Enter to import later in the UI)", "", false)
		if err != nil && !errors.Is(err, io.EOF) {
			errs = append(errs, err)
		}
	}
	if registryPath != "" {
		if err := importRegistry(ctx, out, a, actor, registryPath); err != nil {
			errs = append(errs, err)
		}
	}
	if err := doctor(ctx, out, a); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func chooseScope(ctx context.Context, in *bufio.Reader, out io.Writer, a *app.App, actor access.Actor) error {
	folders, err := a.Mail.Folders(ctx, actor)
	if err != nil {
		return err
	}
	if len(folders) == 0 {
		return errors.New("Graph exposed no readable mail folders")
	}
	for index, folder := range folders {
		fmt.Fprintf(out, "%d. %s\n", index+1, folder.Name)
	}
	choice, err := prompt(in, out, "Choose folder numbers, comma-separated", "", false)
	if err != nil {
		return err
	}
	var ids []string
	for part := range strings.SplitSeq(choice, ",") {
		pos, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || pos < 1 || pos > len(folders) {
			return errors.New("invalid folder number")
		}
		ids = append(ids, folders[pos-1].ID)
	}
	value, err := prompt(in, out, "Recent days", "7", false)
	if err != nil {
		return err
	}
	days, err := strconv.Atoi(value)
	if err != nil {
		return errors.New("recent days must be a number")
	}
	_, err = a.Mail.SetScope(ctx, actor, mailsync.ScopeInput{FolderIDs: ids, Days: days})
	return err
}

func importRegistry(ctx context.Context, out io.Writer, a *app.App, actor access.Actor, filename string) error {
	input, err := os.Open(filename)
	if err != nil {
		return errors.New("cannot open System Registry file")
	}
	defer input.Close()
	rev, err := registry.Import(ctx, a.DB, actor, input)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Imported System Registry revision %d.\n", rev.ID)
	return nil
}

func prompt(in *bufio.Reader, out io.Writer, label, defaultValue string, skip bool) (string, error) {
	if skip {
		return defaultValue, nil
	}
	if defaultValue != "" {
		fmt.Fprintf(out, "%s [%s] ", label, defaultValue)
	} else {
		fmt.Fprintf(out, "%s ", label)
	}
	value, err := in.ReadString('\n')
	if err != nil && value == "" {
		return "", err
	}
	return first(strings.TrimSpace(value), defaultValue), nil
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func dataDir() (string, error) {
	if configured := os.Getenv("MAILOPS_DATA_DIR"); configured != "" {
		return configured, nil
	}
	if runtime.GOOS == "darwin" {
		home, err := os.UserHomeDir()
		return filepath.Join(home, "Library", "Application Support", "MailOps"), err
	}
	base, err := os.UserConfigDir()
	return filepath.Join(base, "MailOps"), err
}

func readConfig(dir string) (Config, error) {
	filename := filepath.Join(dir, "config.json")
	info, err := os.Lstat(filename)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 16<<10 {
		return Config{}, errors.New("config.json must be a private regular file")
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, errors.New("invalid local configuration")
	}
	return cfg, nil
}

func writeConfig(dir string, cfg Config) error {
	f, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(cfg)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "config.json"))
}

func (c Config) runner(dir string) decision.RunnerConfig {
	cfg := decision.RunnerConfig{CodexPath: c.CodexPath, CodexHome: c.CodexHome, DataDir: dir, RunnerUID: c.RunnerUID}
	if cfg.CodexPath == "" {
		cfg.CodexPath, _ = exec.LookPath("codex")
	}
	if c.RunnerUser != "" {
		cfg.LauncherPath = "/usr/bin/sudo"
		cfg.LauncherArgs = []string{"-n", "-u", c.RunnerUser, "--"}
	}
	return cfg
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		build := ""
		var dirty bool
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				build = setting.Value
			}
			if setting.Key == "vcs.modified" {
				dirty = setting.Value == "true"
			}
		}
		if build != "" {
			if dirty {
				build += "+dirty"
			}
			return build
		}
	}
	return "development"
}

package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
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
	"github.com/cyljacky02/fumeki/internal/store"
	"github.com/cyljacky02/fumeki/internal/web"
)

var version string

type Config struct {
	Source         string `json:"source,omitempty"`
	Tenant         string `json:"tenant,omitempty"`
	ClientID       string `json:"client_id,omitempty"`
	OutlookStoreID string `json:"outlook_store_id,omitempty"`
	CodexPath      string `json:"codex_path,omitempty"`
	CodexHome      string `json:"codex_home,omitempty"`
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
		_, err := fmt.Fprintln(out, "mailops serve|setup|doctor|keygen [-data-dir PATH]")
		return err
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	directory := fs.String("data-dir", "", "protected local data directory (default: MAILOPS_DATA_DIR or OS local app dir)")
	credKeyFile := fs.String("credential-key-file", os.Getenv("MAILOPS_CREDENTIAL_KEY_FILE"), "external private 32-byte key file for sealing Graph credentials (Linux/containers/override)")
	var source, tenant, client, registryPath, codexPath, codexHome *string
	var reauth, preflight, printLoginKey *bool
	var port *int
	var listenAddr, publicOrigin, loginKeyFile, keyOut *string
	switch args[0] {
	case "serve":
		port = fs.Int("port", 10971, "loopback HTTP port when -listen is not set (0 chooses an available port)")
		listenAddr = fs.String("listen", os.Getenv("MAILOPS_LISTEN_ADDR"), "listener host:port (default 127.0.0.1:<port>; e.g. 0.0.0.0:10971 in containers)")
		publicOrigin = fs.String("public-origin", os.Getenv("MAILOPS_PUBLIC_ORIGIN"), "canonical browser origin (required for non-loopback -listen; https:// required off-loopback)")
		loginKeyFile = fs.String("login-key-file", os.Getenv("MAILOPS_LOGIN_KEY_FILE"), "external private file holding the web operator sign-in key")
		printLoginKey = fs.Bool("print-login-key", false, "explicitly allow printing an ephemeral sign-in key to stdout on a non-loopback listener")
	case "setup":
		source = fs.String("source", "", "mail source: graph (default) or outlook-com (Windows Classic Outlook desktop read-only COM)")
		tenant = fs.String("tenant", "", "authorized Entra tenant ID (or organizations)")
		client = fs.String("client-id", "", "tenant-approved Entra public application client ID")
		registryPath = fs.String("registry", "", "System Registry JSON file")
		codexPath = fs.String("codex-path", "", "absolute path to installed Codex CLI")
		codexHome = fs.String("codex-home", "", "optional dedicated CODEX_HOME (default: the Codex CLI's own home)")
		reauth = fs.Bool("reauth", false, "start a fresh delegated Graph login")
	case "doctor":
		preflight = fs.Bool("codex-preflight", false, "also run one synthetic classification through the real Codex runner (no mail is read or sent)")
	case "keygen":
		keyOut = fs.String("out", "", "path to write a new private 32-byte sealing key (must be outside -data-dir and Git)")
	default:
		return errors.New("use mailops serve, setup, doctor, or keygen")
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
	if args[0] == "keygen" {
		return runKeygen(*keyOut, *directory, out)
	}
	resolvedDir, err := resolveDataDir(*directory)
	if err != nil {
		return err
	}
	db, err := app.Open(ctx, resolvedDir)
	if err != nil {
		return err
	}
	defer db.Close()
	cfg, err := readConfig(db)
	if err != nil {
		return err
	}
	secrets := mailsync.ResolveSecretStore(db, *credKeyFile)
	if args[0] == "setup" {
		current := bufio.NewReader(in)
		if *codexPath != "" {
			cfg.CodexPath = *codexPath
		}
		if *codexHome != "" {
			cfg.CodexHome = *codexHome
		}
		selectedSource := strings.ToLower(strings.TrimSpace(first(*source, cfg.Source)))
		if selectedSource == "" {
			selectedSource = "graph"
		}
		if err := refuseSourceSwitch(ctx, db, cfg.Source, selectedSource); err != nil {
			return err
		}
		switch selectedSource {
		case "outlook-com":
			storeID, err := chooseOutlookStore(ctx, current, out, cfg.OutlookStoreID)
			if err != nil {
				return err
			}
			cfg.Source = "outlook-com"
			cfg.OutlookStoreID = storeID
			cfg.Tenant, cfg.ClientID = "", ""
			if err := writeConfig(db, cfg); err != nil {
				return err
			}
			outlook := mailsync.NewOutlookCOM(cfg.OutlookStoreID)
			a := app.New(db, outlook, nil, cfg.runner(db.Dir), buildVersion())
			a.OutlookCOM = outlook
			return setupOutlookCOM(ctx, current, out, a, *registryPath)
		case "graph":
			cfg.Source = "graph"
			cfg.OutlookStoreID = ""
			cfg.Tenant, err = prompt(current, out, "Tenant ID", first(*tenant, cfg.Tenant), *tenant != "")
			if err != nil {
				return err
			}
			cfg.ClientID, err = prompt(current, out, "Authorized public Graph client ID", first(*client, cfg.ClientID), *client != "")
			if err != nil {
				return err
			}
			auth, err := mailsync.NewDeviceAuth(cfg.Tenant, cfg.ClientID, secrets)
			if err != nil {
				return err
			}
			if err := writeConfig(db, cfg); err != nil {
				return err
			}
			a := app.New(db, mailsync.NewGraph(auth, nil), auth, cfg.runner(db.Dir), buildVersion())
			a.GraphSecrets = secrets
			return setup(ctx, current, out, a, *registryPath, *reauth)
		default:
			return errors.New("unsupported -source (use graph or outlook-com)")
		}
	}
	var a *app.App
	if strings.EqualFold(cfg.Source, "outlook-com") {
		outlook := mailsync.NewOutlookCOM(cfg.OutlookStoreID)
		a = app.New(db, outlook, nil, cfg.runner(db.Dir), buildVersion())
		a.OutlookCOM = outlook
	} else {
		var auth *mailsync.DeviceAuth
		if cfg.ClientID != "" {
			auth, err = mailsync.NewDeviceAuth(cfg.Tenant, cfg.ClientID, secrets)
			if err != nil {
				return err
			}
		}
		var tokens mailsync.TokenSource
		if auth != nil {
			tokens = auth
		}
		a = app.New(db, mailsync.NewGraph(tokens, nil), auth, cfg.runner(db.Dir), buildVersion())
		a.GraphSecrets = secrets
	}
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
	bind := strings.TrimSpace(*listenAddr)
	if bind == "" {
		bind = net.JoinHostPort("127.0.0.1", strconv.Itoa(*port))
	}
	keyPath := strings.TrimSpace(*loginKeyFile)
	if keyPath == "" {
		keyPath = probePlatformLoginKeyFile()
	}
	return serve(ctx, out, a, serveOptions{
		listenAddr:    bind,
		publicOrigin:  strings.TrimSpace(*publicOrigin),
		loginKeyFile:  keyPath,
		printLoginKey: *printLoginKey,
	})
}

func runKeygen(outPath, dataDirFlag string, out io.Writer) error {
	if strings.TrimSpace(outPath) == "" {
		return errors.New("keygen requires -out PATH")
	}
	forbidden := strings.TrimSpace(dataDirFlag)
	if forbidden == "" {
		forbidden, _ = resolveDataDir("")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	encoded := []byte(hex.EncodeToString(raw[:]) + "\n")
	clear(raw[:])
	defer clear(encoded)
	if err := store.WritePrivateNewFile(outPath, forbidden, encoded); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "Created private 32-byte credential key at %s\n", outPath)
	return err
}

type serveOptions struct {
	listenAddr    string
	publicOrigin  string
	loginKeyFile  string
	printLoginKey bool
}

func serve(ctx context.Context, out io.Writer, a *app.App, opts serveOptions) error {
	listener, err := net.Listen("tcp", opts.listenAddr)
	if err != nil {
		return err
	}
	defer listener.Close()
	boundAddr := listener.Addr().String()
	bound, err := netip.ParseAddrPort(boundAddr)
	if err != nil {
		return fmt.Errorf("unexpected listener address %q", boundAddr)
	}
	var loginKey string
	loadedFromFile := false
	if opts.loginKeyFile != "" {
		raw, err := store.ReadSecretFile(opts.loginKeyFile, a.DB.Dir, 1024)
		if err != nil {
			return fmt.Errorf("login key file: %w", err)
		}
		loginKey = strings.TrimSpace(string(raw))
		clear(raw)
		if err := web.ValidateLoginKey(loginKey); err != nil {
			return fmt.Errorf("login key file: %w", err)
		}
		loadedFromFile = true
	} else if !bound.Addr().IsLoopback() && !opts.printLoginKey {
		return errors.New("non-loopback listener requires -login-key-file / MAILOPS_LOGIN_KEY_FILE (or explicit -print-login-key for local interactive containers)")
	}
	handler, err := web.New(a.DB, web.Config{
		BoundAddr:    boundAddr,
		PublicOrigin: opts.publicOrigin,
		LoginKey:     loginKey,
	})
	if err != nil {
		return err
	}
	handler.Assets(web.Embedded())
	a.Routes(handler)
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: 30 * time.Second}
	if loadedFromFile {
		fmt.Fprintf(out, "MailOps %s (listening on %s; sign-in key loaded from file)\n", handler.PublicOrigin(), boundAddr)
	} else {
		fmt.Fprintf(out, "MailOps %s\nLocal sign-in key (keep in this terminal) %s\n", handler.PublicOrigin(), handler.LoginKey())
	}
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
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
		}
	}()
	if !workerStopped {
		select {
		case <-workerResult:
		case <-shutdownCtx.Done():
			runErr = errors.Join(runErr, errors.New("worker shutdown deadline exceeded"))
		}
	}
	<-srvDone
	return runErr
}

// refuseSourceSwitch rejects changing the mail source on a data directory
// that already holds mail: Classic Outlook COM and Graph use different
// Mailbox identities, so items, Logical Emails and links would duplicate.
func refuseSourceSwitch(ctx context.Context, db *store.DB, current, selected string) error {
	if current == "" {
		current = "graph"
	}
	if strings.EqualFold(current, selected) {
		return nil
	}
	var scopes int
	if err := db.Read.QueryRowContext(ctx, `SELECT count(*) FROM mail_scope_versions`).Scan(&scopes); err != nil {
		return err
	}
	if scopes > 0 {
		return mailsync.ErrSourceChanged
	}
	return nil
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

func chooseOutlookStore(ctx context.Context, in *bufio.Reader, out io.Writer, existing string) (string, error) {
	stores, err := mailsync.ListOutlookStores(ctx)
	if err != nil {
		return "", err
	}
	if len(stores) == 0 {
		return "", errors.New("Classic Outlook exposed no readable mail stores")
	}
	if len(stores) == 1 {
		fmt.Fprintf(out, "Using Classic Outlook store: %s\n", stores[0].DisplayName)
		return stores[0].StoreID, nil
	}
	defaultChoice := "1"
	for i, st := range stores {
		fmt.Fprintf(out, "%d. %s\n", i+1, st.DisplayName)
		if existing != "" && strings.EqualFold(st.StoreID, existing) {
			defaultChoice = strconv.Itoa(i + 1)
		}
	}
	choice, err := prompt(in, out, "Choose Classic Outlook store number to pin", defaultChoice, false)
	if err != nil {
		return "", err
	}
	pos, err := strconv.Atoi(strings.TrimSpace(choice))
	if err != nil || pos < 1 || pos > len(stores) {
		return "", errors.New("invalid Classic Outlook store number")
	}
	return stores[pos-1].StoreID, nil
}

func setupOutlookCOM(ctx context.Context, in *bufio.Reader, out io.Writer, a *app.App, registryPath string) error {
	actor := access.Operator()
	var errs []error
	if err := a.Mail.CheckMailbox(ctx, actor); err != nil {
		fmt.Fprintf(out, "Classic Outlook BLOCKED. %s\n", err)
		errs = append(errs, err)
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

func resolveDataDir(flagValue string) (string, error) {
	if configured := strings.TrimSpace(flagValue); configured != "" {
		return configured, nil
	}
	if configured := strings.TrimSpace(os.Getenv("MAILOPS_DATA_DIR")); configured != "" {
		return configured, nil
	}
	return defaultDataDir()
}

func readConfig(db *store.DB) (Config, error) {
	data, err := db.ReadPrivateFile("config.json", 16<<10)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("config.json must be a private regular file: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, errors.New("invalid local configuration")
	}
	return cfg, nil
}

func writeConfig(db *store.DB, cfg Config) error {
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return db.WritePrivateFile("config.json", append(data, '\n'))
}

func (c Config) runner(dir string) decision.RunnerConfig {
	cfg := decision.RunnerConfig{CodexPath: c.CodexPath, CodexHome: c.CodexHome, DataDir: dir}
	if cfg.CodexPath == "" {
		cfg.CodexPath = discoverCodexPath()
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

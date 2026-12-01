package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/patricksimpson/izerop-cli/internal/auth"
	"github.com/patricksimpson/izerop-cli/pkg/api"
	"github.com/patricksimpson/izerop-cli/pkg/config"
	izcrypto "github.com/patricksimpson/izerop-cli/pkg/crypto"
	"github.com/patricksimpson/izerop-cli/pkg/mcp"
	"github.com/patricksimpson/izerop-cli/pkg/sync"
	"github.com/patricksimpson/izerop-cli/pkg/sync2"
	"github.com/patricksimpson/izerop-cli/pkg/updater"
	"github.com/patricksimpson/izerop-cli/pkg/watcher"
)

// version is set at build time via -ldflags
var version = "dev"

// activeProfile is the profile used for this invocation.
// Defaults to the user's configured active profile (set via `izerop profile use <name>`).
var activeProfile string

func main() {
	// Save original args before any modification
	originalArgs = make([]string, len(os.Args))
	copy(originalArgs, os.Args)

	// Extract --server and --profile flags before command parsing
	args := os.Args[1:]
	var serverOverride string
	var filtered []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--server" && i+1 < len(args) {
			serverOverride = args[i+1]
			i++
		} else if len(args[i]) > 9 && args[i][:9] == "--server=" {
			serverOverride = args[i][9:]
		} else if args[i] == "--profile" && i+1 < len(args) {
			activeProfile = args[i+1]
			i++
		} else if len(args[i]) > 10 && args[i][:10] == "--profile=" {
			activeProfile = args[i][10:]
		} else {
			filtered = append(filtered, args[i])
		}
	}
	os.Args = append([]string{os.Args[0]}, filtered...)

	// If no --profile flag was given, use the configured default profile
	if activeProfile == "" {
		activeProfile = config.GetActiveProfile()
	}

	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cfg, err := config.LoadProfile(activeProfile)
	if err != nil && os.Args[1] != "login" && os.Args[1] != "version" && os.Args[1] != "help" && os.Args[1] != "profile" && os.Args[1] != "encrypt" && os.Args[1] != "decrypt" && os.Args[1] != "drop" && os.Args[1] != "drops" {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		fmt.Fprintf(os.Stderr, "Run 'izerop login' to configure.\n")
		os.Exit(1)
	}

	// --server flag takes highest priority
	if serverOverride != "" && cfg != nil {
		cfg.ServerURL = serverOverride
	}

	switch os.Args[1] {
	case "version":
		v := strings.TrimPrefix(version, "v")
		fmt.Printf("izerop-cli v%s\n", v)
	case "login":
		if err := auth.Login(); err != nil {
			fmt.Fprintf(os.Stderr, "Login failed: %v\n", err)
			os.Exit(1)
		}
	case "status":
		cmdStatus(cfg)
	case "sync":
		cmdSync(cfg)
	case "reconcile":
		cmdReconcile(cfg)
	case "push":
		cmdPush(cfg)
	case "import":
		cmdImport(cfg)
	case "encrypt":
		cmdEncrypt()
	case "decrypt":
		cmdDecrypt()
	case "url":
		cmdURL(cfg)
	case "visibility":
		cmdVisibility(cfg)
	case "search":
		cmdSearch(cfg)
	case "mcp":
		cmdMCP(cfg)
	case "drop", "drops":
		cmdDrop(cfg, serverOverride)
	case "versions":
		cmdVersions(cfg)
	case "conflicts":
		cmdConflicts(cfg)
	case "pull":
		cmdPull(cfg)
	case "ls":
		cmdList(cfg)
	case "mkdir":
		cmdMkdir(cfg)
	case "rm":
		cmdRm(cfg)
	case "mv":
		cmdMv(cfg)
	case "watch":
		if len(os.Args) > 2 {
			switch os.Args[2] {
			case "start":
				// izerop watch start [--all]
				for _, arg := range os.Args[3:] {
					if arg == "--all" {
						startAllWatchers()
						return
					}
				}
				// Single profile: treat as regular watch --daemon
				os.Args = append(os.Args[:2], append(os.Args[3:], "--daemon")...)
				cmdWatch(cfg)
				return
			case "stop":
				// izerop watch stop [--all]
				for _, arg := range os.Args[3:] {
					if arg == "--all" {
						stopAllWatchers()
						return
					}
				}
				cmdWatchStop()
				return
			case "status":
				cmdWatchStatus()
				return
			case "help", "--help", "-h":
				printCommandHelp("watch")
				return
			}
		}
		// Handle legacy flags
		for _, arg := range os.Args[2:] {
			if arg == "--stop" {
				cmdWatchStop()
				return
			}
			if arg == "--status" {
				cmdWatchStatus()
				return
			}
		}
		for _, arg := range os.Args[2:] {
			if arg == "--all" {
				startAllWatchers()
				return
			}
		}
		cmdWatch(cfg)
	case "logs":
		cmdLogs()
	case "update":
		cmdUpdate()
	case "profile":
		cmdProfile()
	case "client":
		cmdClient(cfg)
	case "help":
		if len(os.Args) > 2 {
			printCommandHelp(os.Args[2])
		} else {
			printUsage()
		}
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func newClient(cfg *config.Config) *api.Client {
	client := api.NewClient(cfg.ServerURL, cfg.Token)
	client.ClientKey = cfg.EnsureClientKey(activeProfile)
	return client
}

func cmdStatus(cfg *config.Config) {
	profiles, _ := config.ListProfiles()
	if len(profiles) == 0 {
		profiles = []string{activeProfile}
	}

	for i, name := range profiles {
		if i > 0 {
			fmt.Println()
		}

		pcfg, err := config.LoadProfile(name)
		if err != nil {
			fmt.Printf("Profile: %s (error: %v)\n", name, err)
			continue
		}

		active := ""
		if name == activeProfile {
			active = " ★"
		}
		fmt.Printf("Profile: %s%s\n", name, active)
		fmt.Printf("Server:  %s\n", pcfg.ServerURL)
		if pcfg.SyncDir != "" {
			fmt.Printf("Sync:    %s\n", pcfg.SyncDir)
		}

		// Watcher status
		running, pid := getWatcherStatusForProfile(name)
		if running {
			fmt.Printf("Watcher: ✅ running (PID %d)\n", pid)
			if statInfo, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err == nil {
				uptime := time.Since(statInfo.ModTime()).Truncate(time.Second)
				fmt.Printf("Uptime:  %s\n", uptime)
			}
		} else {
			fmt.Printf("Watcher: ⏹ not running\n")
		}

		// Remote stats
		if pcfg.Token != "" {
			client := api.NewClient(pcfg.ServerURL, pcfg.Token)
			status, err := client.GetSyncStatus()
			if err != nil {
				fmt.Printf("Remote:  error (%v)\n", err)
			} else {
				fmt.Printf("Files:   %d\n", status.FileCount)
				fmt.Printf("Dirs:    %d\n", status.DirectoryCount)
				fmt.Printf("Size:    %s\n", formatSize(status.TotalSize))
			}
		}

		// Local state
		if pcfg.SyncDir != "" {
			// Try v2 state first
			v2state, _ := sync2.LoadState(name)
			if len(v2state.Files) > 0 {
				fmt.Printf("Tracked: %d files (sync v2)\n", len(v2state.Files))
				conflicts, _ := sync2.LoadConflicts(name)
				if unresolved := conflicts.Unresolved(); len(unresolved) > 0 {
					fmt.Printf("Conflicts: %d unresolved\n", len(unresolved))
				}
			} else {
				state, _ := sync.LoadState(name)
				fmt.Printf("Tracked: %d files, %d notes (sync v1)\n", len(state.Files), len(state.Notes))
			}
		}
	}
}

// getWatcherStatusForProfile checks if a profile's watcher is running.
func getWatcherStatusForProfile(profile string) (bool, int) {
	pidPath := profilePIDPath(profile)
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return false, 0
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return false, 0
	}

	proc, err := os.FindProcess(pid)
	if err != nil {
		return false, 0
	}

	if err := proc.Signal(syscall.Signal(0)); err != nil {
		os.Remove(pidPath)
		return false, 0
	}

	return true, pid
}

func cmdSync(cfg *config.Config) {
	// Usage: izerop sync [<directory>] [--push-only] [--pull-only] [--verbose] [--legacy]
	syncDir := cfg.SyncDir
	pushOnly := false
	pullOnly := false
	verbose := false
	legacy := false

	for i := 2; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--push-only":
			pushOnly = true
		case "--pull-only":
			pullOnly = true
		case "--verbose", "-v":
			verbose = true
		case "--legacy":
			legacy = true
		default:
			if !strings.HasPrefix(os.Args[i], "--") {
				syncDir = os.Args[i]
			}
		}
	}

	if syncDir == "" {
		syncDir = "."
	}

	absDir, err := filepath.Abs(syncDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid directory: %v\n", err)
		os.Exit(1)
	}
	syncDir = absDir

	info, err := os.Stat(syncDir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "Not a directory: %s\n", syncDir)
		os.Exit(1)
	}

	client := newClient(cfg)
	client.RegisterClient(cfg.EnsureClientKey(activeProfile), cfg.ClientName, config.Platform(), version)

	if legacy {
		cmdSyncLegacy(cfg, client, syncDir, pushOnly, pullOnly, verbose)
		return
	}

	// v2 sync engine
	fmt.Printf("Syncing: %s ↔ %s\n", syncDir, cfg.ServerURL)

	// Acquire sync lock to prevent concurrent operations
	lock, lockErr := sync2.AcquireSyncLock(activeProfile)
	if lockErr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", lockErr)
		os.Exit(1)
	}
	defer lock.Release()

	// Auto-migrate v1 state if needed
	if _, migrated, err := sync2.MigrateIfNeeded(activeProfile); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: state migration failed: %v\n", err)
	} else if migrated {
		fmt.Println("📦 Migrated sync state v1 → v2")
	}

	engine := sync2.NewEngine(client, syncDir, activeProfile)
	engine.Verbose = verbose

	if pushOnly {
		fmt.Println("⬆ Pushing local changes...")
		result, err := engine.SyncPush()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Push error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("  Pushed: %d, Deleted: %d, Conflicts: %d, Skipped: %d\n",
			result.Pushed, result.Deleted, result.Conflicts, result.Skipped)
		for _, e := range result.Errors {
			fmt.Fprintf(os.Stderr, "  ⚠ %s\n", e)
		}
	} else if pullOnly {
		fmt.Println("⬇ Pulling remote changes...")
		result, err := engine.SyncPull()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Pull error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("  Pulled: %d, Deleted: %d, Conflicts: %d, Skipped: %d\n",
			result.Pulled, result.Deleted, result.Conflicts, result.Skipped)
		for _, e := range result.Errors {
			fmt.Fprintf(os.Stderr, "  ⚠ %s\n", e)
		}
	} else {
		fmt.Println("🔄 Running three-way sync...")
		result, err := engine.Sync()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Sync error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("  Pushed: %d, Pulled: %d, Deleted: %d, Conflicts: %d, Skipped: %d\n",
			result.Pushed, result.Pulled, result.Deleted, result.Conflicts, result.Skipped)
		for _, e := range result.Errors {
			fmt.Fprintf(os.Stderr, "  ⚠ %s\n", e)
		}
	}

	// Show conflict count if any
	conflicts, _ := sync2.LoadConflicts(activeProfile)
	if unresolved := conflicts.Unresolved(); len(unresolved) > 0 {
		fmt.Printf("\n⚠ %d unresolved conflict(s) — run 'izerop conflicts' to resolve\n", len(unresolved))
	}

	fmt.Println("✅ Sync complete")
}

// cmdSyncLegacy runs the v1 sync engine (for --legacy flag).
func cmdSyncLegacy(cfg *config.Config, client *api.Client, syncDir string, pushOnly, pullOnly, verbose bool) {
	sync.MigrateState(activeProfile, syncDir)
	state, _ := sync.LoadState(activeProfile)
	engine := sync.NewEngine(client, syncDir, state)
	engine.Verbose = verbose

	fmt.Printf("Syncing (legacy): %s ↔ %s\n", syncDir, cfg.ServerURL)

	if !pushOnly {
		fmt.Println("⬇ Pulling remote changes...")
		pullResult, newCursor, err := engine.PullSync(state.Cursor)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Pull error: %v\n", err)
		} else {
			state.Cursor = newCursor
			fmt.Printf("  Downloaded: %d, Deleted: %d, Conflicts: %d, Skipped: %d\n",
				pullResult.Downloaded, pullResult.Deleted, pullResult.Conflicts, pullResult.Skipped)
			for _, e := range pullResult.Errors {
				fmt.Fprintf(os.Stderr, "  ⚠ %s\n", e)
			}
		}
	}

	if !pullOnly {
		fmt.Println("⬆ Pushing local changes...")
		pushResult, err := engine.PushSync()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Push error: %v\n", err)
		} else {
			fmt.Printf("  Uploaded: %d, Conflicts: %d, Skipped: %d\n",
				pushResult.Uploaded, pushResult.Conflicts, pushResult.Skipped)
			for _, e := range pushResult.Errors {
				fmt.Fprintf(os.Stderr, "  ⚠ %s\n", e)
			}
		}
	}

	if err := sync.SaveState(activeProfile, state); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not save sync state: %v\n", err)
	}
	fmt.Println("✅ Sync complete (legacy)")
}

func cmdReconcile(cfg *config.Config) {
	// Usage: izerop reconcile [<directory>] [--verbose] [--legacy]
	syncDir := cfg.SyncDir
	verbose := false
	legacy := false

	for i := 2; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--verbose", "-v":
			verbose = true
		case "--legacy":
			legacy = true
		default:
			if !strings.HasPrefix(os.Args[i], "--") {
				syncDir = os.Args[i]
			}
		}
	}

	if syncDir == "" {
		syncDir = "."
	}

	absDir, err := filepath.Abs(syncDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid directory: %v\n", err)
		os.Exit(1)
	}
	syncDir = absDir

	info, err := os.Stat(syncDir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "Not a directory: %s\n", syncDir)
		os.Exit(1)
	}

	client := newClient(cfg)

	if legacy {
		// v1 reconcile
		sync.MigrateState(activeProfile, syncDir)
		state, _ := sync.LoadState(activeProfile)
		engine := sync.NewEngine(client, syncDir, state)
		engine.Verbose = verbose

		fmt.Printf("Reconciling (legacy): %s ↔ %s\n", syncDir, cfg.ServerURL)
		fmt.Println("📋 Fetching server manifest...")
		result, err := engine.Reconcile(false)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Reconcile error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("\n  Downloaded: %d\n  Uploaded:   %d\n  Deleted:    %d\n  Conflicts:  %d\n  Skipped:    %d\n",
			result.Downloaded, result.Uploaded, result.Deleted, result.Conflicts, result.Skipped)
		for _, e := range result.Errors {
			fmt.Fprintf(os.Stderr, "  ⚠ %s\n", e)
		}
		if err := sync.SaveState(activeProfile, state); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save state: %v\n", err)
		}
		fmt.Println("\n✅ Reconcile complete (legacy)")
		return
	}

	// v2 reconcile — uses full manifest three-way sync
	fmt.Printf("Reconciling: %s ↔ %s\n", syncDir, cfg.ServerURL)

	if _, migrated, err := sync2.MigrateIfNeeded(activeProfile); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: state migration failed: %v\n", err)
	} else if migrated {
		fmt.Println("📦 Migrated sync state v1 → v2")
	}

	engine := sync2.NewEngine(client, syncDir, activeProfile)
	engine.Verbose = verbose

	fmt.Println("📋 Fetching server manifest...")
	result, err := engine.Sync()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Reconcile error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("\n  Pushed:    %d\n  Pulled:    %d\n  Deleted:   %d\n  Conflicts: %d\n  Skipped:   %d\n",
		result.Pushed, result.Pulled, result.Deleted, result.Conflicts, result.Skipped)
	for _, e := range result.Errors {
		fmt.Fprintf(os.Stderr, "  ⚠ %s\n", e)
	}

	conflicts, _ := sync2.LoadConflicts(activeProfile)
	if unresolved := conflicts.Unresolved(); len(unresolved) > 0 {
		fmt.Printf("\n⚠ %d unresolved conflict(s) — run 'izerop conflicts' to resolve\n", len(unresolved))
	}

	fmt.Println("\n✅ Reconcile complete")
}

func parseDurationSeconds(raw string) (int, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid duration: %s", raw)
		}
		return n * 86400, nil
	}
	if strings.HasSuffix(s, "h") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "h"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid duration: %s", raw)
		}
		return n * 3600, nil
	}
	if strings.HasSuffix(s, "m") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "m"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid duration: %s", raw)
		}
		return n * 60, nil
	}
	n, err := strconv.Atoi(strings.TrimSuffix(s, "s"))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid duration: %s", raw)
	}
	return n, nil
}

func cmdPush(cfg *config.Config) {
	// Usage: izerop push <file> [--dir <directory_id>] [--name <name>] [--public] [--expires 24h|7d] [--password <pw>] [--max-views <n>] [--encrypt] [--passphrase <pass>]
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop push <file> [--dir <directory_id>] [--name <name>] [--public] [--expires 24h|7d] [--password <pw>] [--max-views <n>] [--encrypt] [--passphrase <pass>]\n")
		os.Exit(1)
	}

	filePath := os.Args[2]
	var dirID, name, expiresRaw, password, maxViews, passphrase string
	public := false
	encrypt := false

	for i := 3; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--dir":
			if i+1 < len(os.Args) {
				dirID = os.Args[i+1]
				i++
			}
		case "--name":
			if i+1 < len(os.Args) {
				name = os.Args[i+1]
				i++
			}
		case "--public":
			public = true
		case "--encrypt", "-e":
			encrypt = true
		case "--passphrase":
			if i+1 < len(os.Args) {
				passphrase = os.Args[i+1]
				encrypt = true
				i++
			}
		case "--expires":
			if i+1 < len(os.Args) {
				expiresRaw = os.Args[i+1]
				i++
			}
		case "--password":
			if i+1 < len(os.Args) {
				password = os.Args[i+1]
				i++
			}
		case "--max-views":
			if i+1 < len(os.Args) {
				maxViews = os.Args[i+1]
				i++
			}
		}
	}

	// Verify file exists and is not a symlink
	lstat, err := os.Lstat(filePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "File not found: %s\n", filePath)
		os.Exit(1)
	}
	if lstat.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintf(os.Stderr, "Refusing to push symlink: %s (could exfiltrate files outside sync dir)\n", filePath)
		os.Exit(1)
	}
	info := lstat
	if info.IsDir() {
		fmt.Fprintf(os.Stderr, "Cannot push a directory (yet). Use a file path.\n")
		os.Exit(1)
	}

	client := newClient(cfg)
	uploadPath := filePath
	uploadName := name
	extraFields := map[string]string{}
	generatedPass := false

	if encrypt {
		if passphrase == "" {
			var genErr error
			passphrase, genErr = izcrypto.GeneratePassphrase()
			if genErr != nil {
				fmt.Fprintf(os.Stderr, "Failed to generate passphrase: %v\n", genErr)
				os.Exit(1)
			}
			generatedPass = true
		} else if len(passphrase) < izcrypto.MinPassphraseLen {
			fmt.Fprintf(os.Stderr, "Passphrase must be at least %d characters.\n", izcrypto.MinPassphraseLen)
			os.Exit(1)
		}

		origName := uploadName
		if origName == "" {
			origName = filepath.Base(filePath)
		}
		origType := mime.TypeByExtension(filepath.Ext(origName))
		if origType == "" {
			origType = "application/octet-stream"
		}

		tmpFile, tmpErr := os.CreateTemp("", "izerop-enc-*.izenc")
		if tmpErr != nil {
			fmt.Fprintf(os.Stderr, "Failed to create temp file: %v\n", tmpErr)
			os.Exit(1)
		}
		tmpPath := tmpFile.Name()
		tmpFile.Close()
		defer os.Remove(tmpPath)

		fmt.Printf("🔐 Encrypting %s locally with AES-256-GCM (PBKDF2 600k)...\n", origName)
		if encErr := izcrypto.EncryptFile(filePath, tmpPath, passphrase); encErr != nil {
			fmt.Fprintf(os.Stderr, "Encryption failed: %v\n", encErr)
			os.Exit(1)
		}

		uploadPath = tmpPath
		uploadName = origName
		if !strings.HasSuffix(strings.ToLower(uploadName), ".izenc") {
			uploadName += ".izenc"
		}
		extraFields["client_encrypted"] = "true"
		extraFields["encryption_original_name"] = origName
		extraFields["encryption_original_type"] = origType
	}

	uploadStat, _ := os.Stat(uploadPath)
	uploadSize := info.Size()
	if uploadStat != nil {
		uploadSize = uploadStat.Size()
	}

	fmt.Printf("Uploading %s (%s)...\n", filePath, formatSize(uploadSize))
	if public {
		extraFields["public"] = "true"
	}
	if expiresRaw != "" {
		secs, err := parseDurationSeconds(expiresRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v (use e.g. 1h, 24h, 7d, 30d)\n", err)
			os.Exit(1)
		}
		extraFields["expires_in"] = strconv.Itoa(secs)
	}
	if password != "" {
		extraFields["share_password"] = password
	}
	if maxViews != "" {
		extraFields["max_views"] = maxViews
	}
	if len(extraFields) == 0 {
		extraFields = nil
	}
	file, err := client.UploadFileWithOptions(uploadPath, dirID, uploadName, extraFields)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Upload failed: %v\n", err)
		os.Exit(1)
	}

	publicLabel := ""
	if file.Public {
		publicLabel = " 🌐 public"
	}
	encLabel := ""
	if encrypt {
		encLabel = " 🔐 E2EE"
	}
	fmt.Printf("✅ Uploaded: %s (%s)%s%s\n", file.Name, file.ID[:8], publicLabel, encLabel)
	if file.Public && file.ShortURL != "" {
		fmt.Printf("🔗 %s\n", file.ShortURL)
	} else if file.Public && file.URL != "" {
		fmt.Printf("🔗 %s\n", file.URL)
	}
	if encrypt {
		if generatedPass {
			fmt.Printf("🔑 Passphrase (generated — save & share separately, never sent to izerop): %s\n", passphrase)
		} else {
			fmt.Printf("🔑 Decryption passphrase was never sent to izerop; share it separately with your recipient.\n")
		}
	}

	// Update sync state so future syncs can detect conflicts (only for non-encrypted direct files)
	if !encrypt {
		absPath, _ := filepath.Abs(filePath)
		syncDir := cfg.SyncDir
		if relPath, relErr := filepath.Rel(syncDir, absPath); relErr == nil && !strings.HasPrefix(relPath, "..") {
			localHash, hashErr := sync2.HashFile(absPath)
			if hashErr == nil {
				tree, _ := sync2.LoadState(activeProfile)
				tree.Files[relPath] = sync2.SyncedFile{
					RemoteID:   file.ID,
					LocalHash:  localHash,
					RemoteHash: file.ContentHash,
					Size:       info.Size(),
				}
				sync2.SaveState(activeProfile, tree)
			}
		}
	}
}

func cmdEncrypt() {
	// Usage: izerop encrypt <file> [-o|--out <output.izenc>] [--passphrase <pass>]
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop encrypt <file> [-o|--out <output.izenc>] [--passphrase <pass>]\n")
		os.Exit(1)
	}
	src := os.Args[2]
	outPath := src + ".izenc"
	var passphrase string
	for i := 3; i < len(os.Args); i++ {
		arg := os.Args[i]
		switch {
		case arg == "-o" || arg == "--out" || arg == "--output":
			if i+1 < len(os.Args) {
				outPath = os.Args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "-o="):
			outPath = strings.TrimPrefix(arg, "-o=")
		case strings.HasPrefix(arg, "--out="):
			outPath = strings.TrimPrefix(arg, "--out=")
		case strings.HasPrefix(arg, "--output="):
			outPath = strings.TrimPrefix(arg, "--output=")
		case arg == "--passphrase":
			if i+1 < len(os.Args) {
				passphrase = os.Args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "--passphrase="):
			passphrase = strings.TrimPrefix(arg, "--passphrase=")
		}
	}

	generated := false
	if passphrase == "" {
		var err error
		passphrase, err = izcrypto.GeneratePassphrase()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Failed to generate passphrase: %v\n", err)
			os.Exit(1)
		}
		generated = true
	}

	if err := izcrypto.EncryptFile(src, outPath, passphrase); err != nil {
		fmt.Fprintf(os.Stderr, "Encryption failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("🔐 Encrypted %s → %s\n", src, outPath)
	if generated {
		fmt.Printf("🔑 Passphrase: %s\n", passphrase)
	}
}

func cmdDecrypt() {
	// Usage: izerop decrypt <file.izenc> [-o|--out <output>] [--passphrase <pass>]
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop decrypt <file.izenc> [-o|--out <output>] [--passphrase <pass>]\n")
		os.Exit(1)
	}
	src := os.Args[2]
	outPath := strings.TrimSuffix(src, ".izenc")
	if outPath == src {
		outPath = src + ".decrypted"
	}
	var passphrase string
	for i := 3; i < len(os.Args); i++ {
		arg := os.Args[i]
		switch {
		case arg == "-o" || arg == "--out" || arg == "--output":
			if i+1 < len(os.Args) {
				outPath = os.Args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "-o="):
			outPath = strings.TrimPrefix(arg, "-o=")
		case strings.HasPrefix(arg, "--out="):
			outPath = strings.TrimPrefix(arg, "--out=")
		case strings.HasPrefix(arg, "--output="):
			outPath = strings.TrimPrefix(arg, "--output=")
		case arg == "--passphrase":
			if i+1 < len(os.Args) {
				passphrase = os.Args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "--passphrase="):
			passphrase = strings.TrimPrefix(arg, "--passphrase=")
		}
	}

	if passphrase == "" {
		fmt.Fprint(os.Stderr, "Enter decryption passphrase: ")
		reader := bufio.NewReader(os.Stdin)
		line, _ := reader.ReadString('\n')
		passphrase = strings.TrimSpace(line)
	}

	if err := izcrypto.DecryptFile(src, outPath, passphrase); err != nil {
		fmt.Fprintf(os.Stderr, "Decryption failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("🔓 Decrypted %s → %s\n", src, outPath)
}

func cmdVisibility(cfg *config.Config) {
	// Usage: izerop visibility <file_id_or_name> --public | --private [--password <pw>] [--max-views <n>] [--expires 24h|7d]
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop visibility <file_id_or_name> --public | --private [--password <pw>] [--max-views <n>] [--expires 24h|7d]\n")
		os.Exit(1)
	}

	target := os.Args[2]
	setPublic := false
	setPrivate := false
	var password, maxViews, expiresRaw string

	for i := 3; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--public":
			setPublic = true
		case "--private":
			setPrivate = true
		case "--password":
			if i+1 < len(os.Args) {
				password = os.Args[i+1]
				i++
			}
		case "--max-views":
			if i+1 < len(os.Args) {
				maxViews = os.Args[i+1]
				i++
			}
		case "--expires":
			if i+1 < len(os.Args) {
				expiresRaw = os.Args[i+1]
				i++
			}
		}
	}

	if !setPublic && !setPrivate {
		fmt.Fprintf(os.Stderr, "Specify --public or --private\n")
		os.Exit(1)
	}
	if setPublic && setPrivate {
		fmt.Fprintf(os.Stderr, "Specify --public or --private, not both\n")
		os.Exit(1)
	}

	client := newClient(cfg)

	// Try target as file ID first
	fileID := target
	file, err := client.GetFile(fileID)
	if err != nil {
		// Not a valid ID — try to resolve by filename
		fileID = resolveFileIDByName(client, target)
		if fileID == "" {
			fmt.Fprintf(os.Stderr, "File not found: %s\n", target)
			os.Exit(1)
		}
	} else {
		_ = file
	}

	updates := map[string]string{
		"public": strconv.FormatBool(setPublic),
	}
	if password != "" {
		updates["share_password"] = password
	}
	if maxViews != "" {
		updates["max_views"] = maxViews
	}
	if expiresRaw != "" {
		secs, err := parseDurationSeconds(expiresRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
		updates["expires_in"] = strconv.Itoa(secs)
	}

	updated, err := client.UpdateFile(fileID, updates)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to update visibility: %v\n", err)
		os.Exit(1)
	}

	if updated.Public {
		fmt.Printf("🌐 %s is now public\n", updated.Name)
		if updated.ShortURL != "" {
			fmt.Printf("🔗 %s\n", updated.ShortURL)
		}
	} else {
		fmt.Printf("🔒 %s is now private\n", updated.Name)
	}
}

func cmdMCP(cfg *config.Config) {
	client := newClient(cfg)
	srv := mcp.NewServer(client, version)
	if err := srv.Run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "MCP server error: %v\n", err)
		os.Exit(1)
	}
}

func cmdSearch(cfg *config.Config) {
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop search <query>\n")
		os.Exit(1)
	}
	query := strings.Join(os.Args[2:], " ")
	client := newClient(cfg)
	files, err := client.SearchFiles(query)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Search failed: %v\n", err)
		os.Exit(1)
	}
	if len(files) == 0 {
		fmt.Printf("No files matching %q\n", query)
		return
	}
	for _, f := range files {
		vis := "🔒"
		link := ""
		if f.Public {
			vis = "🌐"
			if f.ShortURL != "" {
				link = "  " + f.ShortURL
			}
		}
		views := ""
		if f.ViewsCount > 0 {
			views = fmt.Sprintf("  (%d views)", f.ViewsCount)
		}
		fmt.Printf("%s %-36s %8s%s%s\n", vis, f.Path, formatSize(f.Size), link, views)
	}
}

func cmdVersions(cfg *config.Config) {
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop versions <file_id_or_name>\n")
		os.Exit(1)
	}
	target := os.Args[2]
	client := newClient(cfg)

	fileID := target
	file, err := client.GetFile(fileID)
	if err != nil {
		fileID = resolveFileIDByName(client, target)
		if fileID == "" {
			fmt.Fprintf(os.Stderr, "File not found: %s\n", target)
			os.Exit(1)
		}
		file, err = client.GetFile(fileID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Failed to fetch file: %v\n", err)
			os.Exit(1)
		}
	}

	currentVer, versions, err := client.ListFileVersions(fileID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to fetch versions: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("📄 %s (current: v%d)", file.Name, currentVer)
	if file.Public && file.ShortURL != "" {
		fmt.Printf("  🔗 %s", file.ShortURL)
	}
	fmt.Println()
	if len(versions) == 0 {
		fmt.Println("  No previous versions saved yet.")
		return
	}
	for _, v := range versions {
		link := v.ShortURL
		if !file.Public || link == "" {
			link = v.URL
		}
		fmt.Printf("  v%-3d %8s  %s  %s\n", v.VersionNumber, formatSize(v.Size), v.CreatedAt, link)
	}
}

// resolveFileIDByName searches remote files for a matching filename and returns its ID.
func resolveFileIDByName(client *api.Client, name string) string {
	dirs, err := client.ListDirectories()
	if err != nil {
		return ""
	}
	for _, dir := range dirs {
		files, err := client.ListFiles(dir.ID)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.Name == name {
				return f.ID
			}
		}
	}
	return ""
}

func cmdConflicts(cfg *config.Config) {
	// Usage: izerop conflicts [--resolve-all --keep local|remote] [--resolve <path> --keep local|remote]
	keepSide := ""  // "local" or "remote"
	resolveAll := false
	resolvePath := ""

	for i := 2; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--resolve-all":
			resolveAll = true
		case "--resolve":
			if i+1 < len(os.Args) {
				resolvePath = os.Args[i+1]
				i++
			}
		case "--keep":
			if i+1 < len(os.Args) {
				keepSide = os.Args[i+1]
				i++
			}
		// Legacy flags — map to new behavior
		case "--clean":
			resolveAll = true
		case "--keep-local":
			keepSide = "local"
		case "--keep-remote":
			keepSide = "remote"
		}
	}

	conflicts, _ := sync2.LoadConflicts(activeProfile)
	unresolved := conflicts.Unresolved()

	if len(unresolved) == 0 {
		fmt.Println("No conflicts. ✅")
		return
	}

	// List conflicts
	fmt.Printf("Found %d conflict(s):\n\n", len(unresolved))
	for _, c := range unresolved {
		localLabel := c.LocalHash
		if len(localLabel) > 8 {
			localLabel = localLabel[:8]
		}
		remoteLabel := c.RemoteHash
		if remoteLabel == "" {
			remoteLabel = "(deleted)"
		} else if len(remoteLabel) > 8 {
			remoteLabel = remoteLabel[:8]
		}
		fmt.Printf("  ⚠ %s\n    local: %s  remote: %s  detected: %s\n",
			c.Path, localLabel, remoteLabel, c.DetectedAt.Format("2006-01-02 15:04"))
	}

	if !resolveAll && resolvePath == "" {
		fmt.Println("\nTo resolve:")
		fmt.Println("  izerop conflicts --resolve <path> --keep local    # keep your version")
		fmt.Println("  izerop conflicts --resolve <path> --keep remote   # keep server version")
		fmt.Println("  izerop conflicts --resolve-all --keep local       # keep all local versions")
		fmt.Println("  izerop conflicts --resolve-all --keep remote      # keep all remote versions")
		return
	}

	if keepSide != "local" && keepSide != "remote" {
		fmt.Fprintf(os.Stderr, "Specify --keep local or --keep remote\n")
		os.Exit(1)
	}

	client := newClient(cfg)
	syncDir := cfg.SyncDir
	if syncDir == "" {
		syncDir = "."
	}
	absDir, _ := filepath.Abs(syncDir)
	engine := sync2.NewEngine(client, absDir, activeProfile)

	keepLocal := keepSide == "local"
	resolved := 0

	toResolve := unresolved
	if resolvePath != "" {
		toResolve = nil
		for _, c := range unresolved {
			if c.Path == resolvePath {
				toResolve = append(toResolve, c)
				break
			}
		}
		if len(toResolve) == 0 {
			fmt.Fprintf(os.Stderr, "No conflict found for path: %s\n", resolvePath)
			os.Exit(1)
		}
	}

	for _, c := range toResolve {
		if err := engine.ResolveConflict(c, keepLocal); err != nil {
			fmt.Fprintf(os.Stderr, "  ✗ %s: %v\n", c.Path, err)
			continue
		}
		conflicts.Resolve(c.Path)
		side := "local"
		if !keepLocal {
			side = "remote"
		}
		fmt.Printf("  ✅ %s (kept %s)\n", c.Path, side)
		resolved++
	}

	if err := sync2.SaveConflicts(activeProfile, conflicts); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not save conflict state: %v\n", err)
	}

	fmt.Printf("\n✅ Resolved %d conflict(s)\n", resolved)
}

func printFileURL(cfg *config.Config, f *api.FileEntry, wantAsset, wantStable bool) {
	if wantAsset && f.URL != "" {
		fmt.Println(f.URL)
		return
	}
	if wantStable && f.StableURL != "" {
		fmt.Println(f.StableURL)
		return
	}
	if f.ShortURL != "" {
		fmt.Println(f.ShortURL)
		return
	}
	if f.URL != "" {
		fmt.Println(f.URL)
		return
	}
	fmt.Printf("%s/api/v1/files/%s/download\n", cfg.ServerURL, f.ID)
}

func cmdURL(cfg *config.Config) {
	// Usage: izerop url <file> [--asset] [--stable]
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop url <file> [--asset] [--stable]\n")
		os.Exit(1)
	}

	filePath := os.Args[2]
	wantAsset := false
	wantStable := false
	for i := 3; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--asset", "--raw":
			wantAsset = true
		case "--stable":
			wantStable = true
		}
	}

	client := newClient(cfg)

	// Try direct ID lookup first
	if file, err := client.GetFile(filePath); err == nil {
		printFileURL(cfg, file, wantAsset, wantStable)
		return
	}

	// Resolve to absolute path for sync state lookup
	absPath, err := filepath.Abs(filePath)
	if err == nil {
		syncDir := cfg.SyncDir
		if syncDir != "" {
			absSyncDir, _ := filepath.Abs(syncDir)
			if strings.HasPrefix(absPath, absSyncDir+"/") {
				relPath, _ := filepath.Rel(absSyncDir, absPath)
				state, _ := sync.LoadState(activeProfile)

				if rec, ok := state.Files[relPath]; ok && rec.RemoteID != "" {
					if file, err := client.GetFile(rec.RemoteID); err == nil {
						printFileURL(cfg, file, wantAsset, wantStable)
						return
					}
				}
				if noteID, ok := state.Notes[relPath]; ok {
					if file, err := client.GetFile(noteID); err == nil {
						printFileURL(cfg, file, wantAsset, wantStable)
						return
					}
				}
			}
		}
	}

	// Fast search via API ?q=
	fileName := filepath.Base(filePath)
	if matches, err := client.SearchFiles(fileName); err == nil {
		for i := range matches {
			if matches[i].Name == fileName {
				printFileURL(cfg, &matches[i], wantAsset, wantStable)
				return
			}
		}
	}

	fmt.Fprintf(os.Stderr, "File not found on server: %s\n", fileName)
	os.Exit(1)
}

func cmdPull(cfg *config.Config) {
	// Usage: izerop pull <file_id> [-o|--out <path>]
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop pull <file_id> [-o|--out <path>]\n")
		os.Exit(1)
	}

	fileID := os.Args[2]
	var outPath string

	for i := 3; i < len(os.Args); i++ {
		arg := os.Args[i]
		switch {
		case arg == "-o" || arg == "--out" || arg == "--output":
			if i+1 < len(os.Args) {
				outPath = os.Args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "-o="):
			outPath = strings.TrimPrefix(arg, "-o=")
		case strings.HasPrefix(arg, "--out="):
			outPath = strings.TrimPrefix(arg, "--out=")
		case strings.HasPrefix(arg, "--output="):
			outPath = strings.TrimPrefix(arg, "--output=")
		}
	}

	client := newClient(cfg)

	// If no output path, resolve filename from Content-Disposition or file metadata
	if outPath == "" {
		// Download to temp, then rename
		tmpFile, err := os.CreateTemp("", "izerop-dl-*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "Could not create temp file: %v\n", err)
			os.Exit(1)
		}

		fmt.Printf("Downloading %s...\n", fileID)
		filename, err := client.DownloadFile(fileID, tmpFile)
		tmpFile.Close()
		if err != nil {
			os.Remove(tmpFile.Name())
			fmt.Fprintf(os.Stderr, "Download failed: %v\n", err)
			os.Exit(1)
		}

		if filename == "" {
			if entry, metaErr := client.GetFile(fileID); metaErr == nil && entry != nil && entry.Name != "" {
				base := filepath.Base(entry.Name)
				if base != "." && base != string(filepath.Separator) {
					filename = base
				}
			}
		}
		if filename == "" {
			filename = fileID
		}
		outPath = filename

		if err := os.Rename(tmpFile.Name(), outPath); err != nil {
			// Cross-device rename, copy instead
			src, _ := os.Open(tmpFile.Name())
			dst, _ := os.Create(outPath)
			io.Copy(dst, src)
			src.Close()
			dst.Close()
			os.Remove(tmpFile.Name())
		}
	} else {
		f, err := os.Create(outPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Could not create file: %v\n", err)
			os.Exit(1)
		}
		defer f.Close()

		fmt.Printf("Downloading %s...\n", fileID)
		_, err = client.DownloadFile(fileID, f)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Download failed: %v\n", err)
			os.Exit(1)
		}
	}

	info, _ := os.Stat(outPath)
	fmt.Printf("✅ Downloaded: %s (%s)\n", outPath, formatSize(info.Size()))
}

func cmdList(cfg *config.Config) {
	client := newClient(cfg)

	// Optional directory ID as second arg
	dirID := ""
	if len(os.Args) > 2 && !strings.HasPrefix(os.Args[2], "--") {
		dirID = os.Args[2]
	}

	// List directories
	dirs, err := client.ListDirectories()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error listing directories: %v\n", err)
		os.Exit(1)
	}

	if dirID == "" {
		// Show all directories and all files
		for _, d := range dirs {
			fmt.Printf("📁 %-30s  %d files  %s\n", d.Path+"/", d.FileCount, d.ID)

			// List files in this directory
			files, err := client.ListFiles(d.ID)
			if err != nil {
				fmt.Fprintf(os.Stderr, "  ⚠ Error listing files: %v\n", err)
				continue
			}
			for _, f := range files {
				size := formatSize(f.Size)
				fmt.Printf("  📄 %-28s  %8s  %s  %s\n", f.Name, size, f.UpdatedAt, f.ID)
			}
		}

		// Also show files without a directory filter (root-level)
	} else {
		// List files in specific directory
		files, err := client.ListFiles(dirID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error listing files: %v\n", err)
			os.Exit(1)
		}
		if len(files) == 0 {
			fmt.Println("No files found.")
			return
		}
		for _, f := range files {
			size := formatSize(f.Size)
			fmt.Printf("  📄 %-28s  %8s  %s  %s\n", f.Name, size, f.UpdatedAt, f.ID)
		}
	}
}

func cmdMkdir(cfg *config.Config) {
	// Usage: izerop mkdir <name> [--parent <directory_id>]
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop mkdir <name> [--parent <directory_id>]\n")
		os.Exit(1)
	}

	name := os.Args[2]
	var parentID string

	for i := 3; i < len(os.Args); i++ {
		if os.Args[i] == "--parent" && i+1 < len(os.Args) {
			parentID = os.Args[i+1]
			i++
		}
	}

	client := newClient(cfg)

	dir, err := client.CreateDirectory(name, parentID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create directory: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("✅ Created: %s/ (%s)\n", dir.Name, dir.ID)
}

func cmdRm(cfg *config.Config) {
	// Usage: izerop rm <id> [--dir]
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop rm <file_id|directory_id> [--dir]\n")
		os.Exit(1)
	}

	id := os.Args[2]
	isDir := false

	for i := 3; i < len(os.Args); i++ {
		if os.Args[i] == "--dir" {
			isDir = true
		}
	}

	client := newClient(cfg)

	if isDir {
		if err := client.DeleteDirectory(id); err != nil {
			fmt.Fprintf(os.Stderr, "Delete failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("✅ Directory deleted: %s\n", id)
	} else {
		if err := client.DeleteFile(id); err != nil {
			fmt.Fprintf(os.Stderr, "Delete failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("✅ File deleted: %s\n", id)
	}
}

func cmdMv(cfg *config.Config) {
	// Usage: izerop mv <file_id> [--name <new_name>] [--dir <directory_id>]
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: izerop mv <file_id> [--name <new_name>] [--dir <directory_id>]\n")
		os.Exit(1)
	}

	fileID := os.Args[2]
	var newName, newDirID string

	for i := 3; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--name":
			if i+1 < len(os.Args) {
				newName = os.Args[i+1]
				i++
			}
		case "--dir":
			if i+1 < len(os.Args) {
				newDirID = os.Args[i+1]
				i++
			}
		}
	}

	if newName == "" && newDirID == "" {
		fmt.Fprintf(os.Stderr, "Specify --name and/or --dir\n")
		os.Exit(1)
	}

	client := newClient(cfg)

	file, err := client.MoveFile(fileID, newName, newDirID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Move failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("✅ Moved: %s → %s\n", fileID[:8], file.Name)
}

func cmdWatch(cfg *config.Config) {
	// Usage: izerop watch [<directory>] [--interval <seconds>] [--daemon] [--log <path>] [--verbose]
	syncDir := cfg.SyncDir
	interval := 30 * time.Second
	verbose := false
	daemon := false
	logPath := ""

	for i := 2; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--interval":
			if i+1 < len(os.Args) {
				secs, err := strconv.Atoi(os.Args[i+1])
				if err != nil || secs < 1 {
					fmt.Fprintf(os.Stderr, "Invalid interval: %s\n", os.Args[i+1])
					os.Exit(1)
				}
				interval = time.Duration(secs) * time.Second
				i++
			}
		case "--daemon", "-d", "--background":
			daemon = true
		case "--log":
			if i+1 < len(os.Args) {
				logPath = os.Args[i+1]
				i++
			}
		case "--verbose", "-v":
			verbose = true
		default:
			if !strings.HasPrefix(os.Args[i], "--") {
				syncDir = os.Args[i]
			}
		}
	}

	if syncDir == "" {
		syncDir = "."
	}

	absDir, err := filepath.Abs(syncDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid directory: %v\n", err)
		os.Exit(1)
	}
	syncDir = absDir

	info, err := os.Stat(syncDir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "Not a directory: %s\n", syncDir)
		os.Exit(1)
	}

	// Check if a watcher is already running for this profile
	if running, pid := getWatcherStatusForProfile(activeProfile); running {
		fmt.Fprintf(os.Stderr, "⚠ Watcher already running for profile %q (PID %d)\n", activeProfile, pid)
		fmt.Fprintf(os.Stderr, "   Stop it first: izerop --profile %s watch --stop\n", activeProfile)
		os.Exit(1)
	}

	// Daemon mode: fork and exit parent
	if daemon {
		if logPath == "" {
			logPath = defaultLogPath()
		}
		if err := daemonize(logPath); err != nil {
			fmt.Fprintf(os.Stderr, "Daemon failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Set up logger
	logger := log.New(os.Stdout, "", log.LstdFlags)
	if logPath != "" {
		logFile, err := openLogFile(logPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Could not open log file: %v\n", err)
			os.Exit(1)
		}
		defer logFile.Close()
		logger = log.New(logFile, "", log.LstdFlags)
	}

	// Write PID file and daemon args
	pidPath := pidFilePath()
	os.MkdirAll(filepath.Dir(pidPath), 0755)
	os.WriteFile(pidPath, []byte(fmt.Sprintf("%d", os.Getpid())), 0644)
	defer os.Remove(pidPath)

	// Save watch args for restart after update
	watchArgs := os.Args[1:] // everything after the binary name
	argsData, _ := json.Marshal(watchArgs)
	os.WriteFile(watchArgsPath(), argsData, 0644)
	defer os.Remove(watchArgsPath())

	client := newClient(cfg)

	settleTime := time.Duration(cfg.SettleTimeMs) * time.Millisecond

	// Check for --legacy flag
	useLegacy := false
	for _, arg := range os.Args[2:] {
		if arg == "--legacy" {
			useLegacy = true
		}
	}

	if useLegacy {
		w, err := watcher.New(watcher.Config{
			Profile:      activeProfile,
			SyncDir:      syncDir,
			ServerURL:    cfg.ServerURL,
			Client:       client,
			PollInterval: interval,
			SettleTime:   settleTime,
			Verbose:      verbose,
			Logger:       logger,
		})
		if err != nil {
			logger.Fatalf("Failed to start watcher: %v", err)
		}
		if logPath == "" {
			fmt.Printf("👁 Watching (legacy): %s ↔ %s\n", syncDir, cfg.ServerURL)
			fmt.Println("   Press Ctrl+C to stop.")
		}
		if err := w.Run(); err != nil {
			logger.Fatalf("Watcher error: %v", err)
		}
		return
	}

	// v2 watcher
	w2, err := sync2.NewWatcher(sync2.WatcherConfig{
		Profile:      activeProfile,
		SyncDir:      syncDir,
		ServerURL:    cfg.ServerURL,
		Client:       client,
		PollInterval: interval,
		SettleTime:   settleTime,
		Verbose:      verbose,
		Logger:       logger,
	})
	if err != nil {
		logger.Fatalf("Failed to start watcher: %v", err)
	}

	if logPath == "" {
		fmt.Printf("👁 Watching: %s ↔ %s\n", syncDir, cfg.ServerURL)
		fmt.Printf("   engine: sync2, poll: every %s, settle: %s\n", interval, settleTime)
		fmt.Println("   Press Ctrl+C to stop.")
	}

	if err := w2.Run(); err != nil {
		logger.Fatalf("Watcher error: %v", err)
	}
}

// originalArgs stores the full os.Args before --server extraction.
var originalArgs []string

func daemonize(logPath string) error {
	// Re-exec ourselves with --log and without --daemon
	execPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("could not find executable path: %w", err)
	}

	// Use original args (before --server was stripped) to preserve all flags
	srcArgs := originalArgs
	if len(srcArgs) == 0 {
		srcArgs = os.Args
	}

	args := []string{execPath}
	hasProfile := false
	for _, arg := range srcArgs[1:] {
		if arg == "--daemon" || arg == "-d" || arg == "--background" {
			continue
		}
		if arg == "--profile" {
			hasProfile = true
		}
		args = append(args, arg)
	}
	// Always inject --profile so the daemon uses the correct profile
	// even if the active profile changes later
	if !hasProfile {
		args = append(args, "--profile", activeProfile)
	}
	args = append(args, "--log", logPath)

	// Open log file for the child
	os.MkdirAll(filepath.Dir(logPath), 0755)
	logFile, err := openLogFile(logPath)
	if err != nil {
		return err
	}

	attr := &os.ProcAttr{
		Dir:   ".",
		Env:   os.Environ(),
		Files: []*os.File{os.Stdin, logFile, logFile},
	}

	proc, err := os.StartProcess(execPath, args, attr)
	if err != nil {
		logFile.Close()
		return fmt.Errorf("could not start daemon: %w", err)
	}

	fmt.Printf("👁 Daemon started (PID %d)\n", proc.Pid)
	fmt.Printf("   Log: %s\n", logPath)
	fmt.Printf("   Stop: izerop watch --stop\n")

	proc.Release()
	logFile.Close()
	return nil
}

func openLogFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
}

func defaultLogPath() string {
	return profileLogPath(activeProfile)
}

func pidFilePath() string {
	return profilePIDPath(activeProfile)
}

func watchArgsPath() string {
	dir, _ := config.ProfileDir(activeProfile)
	return filepath.Join(dir, "watch.args.json")
}

func profileLogPath(profile string) string {
	p, err := config.ProfileLogPath(profile)
	if err != nil {
		dir, _ := os.UserConfigDir()
		return filepath.Join(dir, "izerop", "watch.log")
	}
	return p
}

func profilePIDPath(profile string) string {
	p, err := config.ProfilePIDPath(profile)
	if err != nil {
		dir, _ := os.UserConfigDir()
		return filepath.Join(dir, "izerop", "watch.pid")
	}
	return p
}

func cmdWatchStop() {
	// If --all flag, stop all profile watchers
	for _, arg := range os.Args[2:] {
		if arg == "--all" {
			stopAllWatchers()
			return
		}
	}

	pidPath := pidFilePath()
	data, err := os.ReadFile(pidPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "No running watcher found for profile %q\n", activeProfile)
		os.Exit(1)
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid PID file\n")
		os.Remove(pidPath)
		os.Exit(1)
	}

	proc, err := os.FindProcess(pid)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Process %d not found\n", pid)
		os.Remove(pidPath)
		os.Exit(1)
	}

	if err := proc.Signal(syscall.SIGTERM); err != nil {
		fmt.Fprintf(os.Stderr, "Could not stop process %d: %v\n", pid, err)
		os.Remove(pidPath)
		os.Exit(1)
	}

	os.Remove(pidPath)
	fmt.Printf("⏹ Stopped watcher for %q (PID %d)\n", activeProfile, pid)
}

func stopAllWatchers() {
	profiles, _ := config.ListProfiles()
	stopped := 0
	for _, name := range profiles {
		running, pid := getWatcherStatusForProfile(name)
		if running {
			proc, _ := os.FindProcess(pid)
			if err := proc.Signal(syscall.SIGTERM); err == nil {
				pidPath := profilePIDPath(name)
				os.Remove(pidPath)
				fmt.Printf("⏹ Stopped %q (PID %d)\n", name, pid)
				stopped++
			}
		}
	}
	if stopped == 0 {
		fmt.Println("No running watchers found.")
	}
}

func startAllWatchers() {
	profiles, _ := config.ListProfiles()
	started := 0
	skipped := 0

	for _, name := range profiles {
		pcfg, err := config.LoadProfile(name)
		if err != nil || pcfg.SyncDir == "" {
			fmt.Printf("  ⏭ %s (no sync dir configured)\n", name)
			skipped++
			continue
		}

		if running, pid := getWatcherStatusForProfile(name); running {
			fmt.Printf("  ✅ %s already running (PID %d)\n", name, pid)
			skipped++
			continue
		}

		// Launch daemon for this profile
		execPath, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "  ✗ %s: could not find executable: %v\n", name, err)
			continue
		}

		cmd := exec.Command(execPath, "--profile", name, "watch", "--daemon")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "  ✗ %s: failed to start: %v\n", name, err)
			continue
		}
		started++
	}

	if started == 0 && skipped == 0 {
		fmt.Println("No profiles configured. Run 'izerop profile add <name>' first.")
	} else {
		fmt.Printf("\n🎯 Started %d, skipped %d\n", started, skipped)
	}
}

func cmdWatchStatus() {
	profiles, _ := config.ListProfiles()
	if len(profiles) == 0 {
		fmt.Println("No profiles configured.")
		return
	}

	fmt.Println("Watcher Status:")
	for _, name := range profiles {
		running, pid := getWatcherStatusForProfile(name)
		pcfg, _ := config.LoadProfile(name)
		syncDir := ""
		if pcfg != nil {
			syncDir = pcfg.SyncDir
		}

		if running {
			uptime := ""
			if statInfo, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err == nil {
				uptime = fmt.Sprintf(", uptime %s", time.Since(statInfo.ModTime()).Truncate(time.Second))
			}
			fmt.Printf("  ✅ %-15s  PID %d%s  %s\n", name, pid, uptime, syncDir)
		} else {
			status := "⏹ not running"
			if syncDir == "" {
				status = "⏭ no sync dir"
			}
			fmt.Printf("  %s %-15s  %s\n", status, name, syncDir)
		}
	}
}

func cmdClient(cfg *config.Config) {
	if cfg == nil {
		fmt.Fprintf(os.Stderr, "Not logged in. Run 'izerop login' first.\n")
		os.Exit(1)
	}

	client := newClient(cfg)
	clientKey := cfg.EnsureClientKey(activeProfile)

	if len(os.Args) < 3 {
		// Show current client info
		info, err := client.RegisterClient(clientKey, cfg.ClientName, config.Platform(), version)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Client Key:  %s\n", info.ClientKey)
		fmt.Printf("Name:        %s\n", info.Name)
		fmt.Printf("Platform:    %s\n", info.Platform)
		fmt.Printf("Version:     %s\n", info.Version)
		fmt.Printf("Last Seen:   %s\n", info.LastSeenAt)
		return
	}

	switch os.Args[2] {
	case "name":
		if len(os.Args) < 4 {
			fmt.Fprintf(os.Stderr, "Usage: izerop client name <name>\n")
			os.Exit(1)
		}
		name := strings.Join(os.Args[3:], " ")
		cfg.ClientName = name
		config.SaveProfile(activeProfile, cfg)

		info, err := client.RegisterClient(clientKey, name, config.Platform(), version)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error updating server: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("✅ Client named %q\n", info.Name)
	case "register":
		info, err := client.RegisterClient(clientKey, cfg.ClientName, config.Platform(), version)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("✅ Client registered: %s (%s)\n", info.Name, info.ClientKey)
	default:
		fmt.Fprintf(os.Stderr, "Unknown client command: %s\n", os.Args[2])
		fmt.Fprintf(os.Stderr, "Usage: izerop client [name <name>|register]\n")
		os.Exit(1)
	}
}

func cmdProfile() {
	if len(os.Args) < 3 {
		// Default: list profiles
		cmdProfileList()
		return
	}

	switch os.Args[2] {
	case "list", "ls":
		cmdProfileList()
	case "add", "create":
		cmdProfileAdd()
	case "remove", "rm", "delete":
		cmdProfileRemove()
	case "use", "switch":
		cmdProfileUse()
	default:
		fmt.Fprintf(os.Stderr, "Unknown profile command: %s\n", os.Args[2])
		fmt.Fprintf(os.Stderr, "Usage: izerop profile [list|add|remove|use]\n")
		os.Exit(1)
	}
}

func cmdProfileList() {
	profiles, err := config.ListProfiles()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error listing profiles: %v\n", err)
		os.Exit(1)
	}
	if len(profiles) == 0 {
		fmt.Println("No profiles configured. Run 'izerop profile add <name>' to create one.")
		return
	}
	current := config.GetActiveProfile()
	for _, name := range profiles {
		marker := "  "
		if name == current {
			marker = "★ "
		}
		pcfg, _ := config.LoadProfile(name)
		server := ""
		if pcfg != nil {
			server = pcfg.ServerURL
		}
		running, _ := getWatcherStatusForProfile(name)
		status := "⏹"
		if running {
			status = "✅"
		}
		fmt.Printf("%s%s %s  %s\n", marker, name, status, server)
	}
}

func cmdProfileAdd() {
	if len(os.Args) < 4 {
		fmt.Fprintf(os.Stderr, "Usage: izerop profile add <name> [--server <url>] [--token <token>] [--sync-dir <path>]\n")
		os.Exit(1)
	}
	name := os.Args[3]

	cfg := &config.Config{
		ServerURL: "https://izerop.com",
	}

	for i := 4; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--server":
			if i+1 < len(os.Args) {
				cfg.ServerURL = os.Args[i+1]
				i++
			}
		case "--token":
			if i+1 < len(os.Args) {
				cfg.Token = os.Args[i+1]
				i++
			}
		case "--sync-dir":
			if i+1 < len(os.Args) {
				cfg.SyncDir = os.Args[i+1]
				i++
			}
		}
	}

	if err := config.SaveProfile(name, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Error creating profile: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("✅ Profile %q created\n", name)
	if cfg.Token == "" {
		fmt.Printf("   Set token: izerop --profile %s login\n", name)
	}
}

func cmdProfileRemove() {
	if len(os.Args) < 4 {
		fmt.Fprintf(os.Stderr, "Usage: izerop profile remove <name>\n")
		os.Exit(1)
	}
	name := os.Args[3]

	// Stop watcher if running
	if running, _ := getWatcherStatusForProfile(name); running {
		fmt.Fprintf(os.Stderr, "Stop the watcher first: izerop --profile %s watch --stop\n", name)
		os.Exit(1)
	}

	if err := config.DeleteProfile(name); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("🗑 Profile %q removed\n", name)

	// If we removed the active profile, switch to default
	if config.GetActiveProfile() == name {
		config.SetActiveProfile(config.DefaultProfile)
	}
}

func cmdProfileUse() {
	if len(os.Args) < 4 {
		fmt.Fprintf(os.Stderr, "Usage: izerop profile use <name>\n")
		os.Exit(1)
	}
	name := os.Args[3]

	// Verify profile exists
	if _, err := config.LoadProfile(name); err != nil {
		fmt.Fprintf(os.Stderr, "Profile %q not found\n", name)
		os.Exit(1)
	}

	if err := config.SetActiveProfile(name); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("★ Active profile: %s\n", name)
}

func cmdLogs() {
	// Usage: izerop logs [--tail <n>] [--follow] [--profile <name>]
	logPath := defaultLogPath()
	tail := 50
	follow := false

	for i := 2; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--tail", "-n":
			if i+1 < len(os.Args) {
				n, err := strconv.Atoi(os.Args[i+1])
				if err == nil {
					tail = n
				}
				i++
			}
		case "--follow", "-f":
			follow = true
		case "--path":
			if i+1 < len(os.Args) {
				logPath = os.Args[i+1]
				i++
			}
		}
	}

	if _, err := os.Stat(logPath); err != nil {
		fmt.Fprintf(os.Stderr, "No log file found at %s\n", logPath)
		os.Exit(1)
	}

	if follow {
		args := []string{"-n", strconv.Itoa(tail), "-f", logPath}
		proc := exec.Command("tail", args...)
		proc.Stdout = os.Stdout
		proc.Stderr = os.Stderr

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			if proc.Process != nil {
				proc.Process.Kill()
			}
		}()

		proc.Run()
	} else {
		args := []string{"-n", strconv.Itoa(tail), logPath}
		proc := exec.Command("tail", args...)
		proc.Stdout = os.Stdout
		proc.Stderr = os.Stderr
		proc.Run()
	}
}

func cmdUpdate() {
	v := strings.TrimPrefix(version, "v")
	fmt.Printf("Current version: v%s\n", v)
	fmt.Println("Checking for updates...")

	release, err := updater.CheckForUpdate(v)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Update check failed: %v\n", err)
		os.Exit(1)
	}

	if release == nil {
		fmt.Println("✅ Already up to date!")
		return
	}

	fmt.Printf("New version available: %s\n", release.TagName)

	asset := updater.FindAsset(release)
	if asset == nil {
		fmt.Fprintf(os.Stderr, "No binary available for your platform. Download manually:\n  %s\n", release.HTMLURL)
		os.Exit(1)
	}

	fmt.Printf("Downloading %s (%s)...\n", asset.Name, formatSize(asset.Size))

	if err := updater.DownloadAndReplace(asset); err != nil {
		fmt.Fprintf(os.Stderr, "Update failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("✅ Updated to %s!\n", release.TagName)

	// Restart daemon if running
	pidPath := pidFilePath()
	if data, err := os.ReadFile(pidPath); err == nil {
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err == nil {
			if proc, err := os.FindProcess(pid); err == nil {
				if err := proc.Signal(syscall.Signal(0)); err == nil {
					// Daemon is running — stop it
					fmt.Printf("Restarting watcher daemon (PID %d)...\n", pid)
					proc.Signal(syscall.SIGTERM)
					// Wait briefly for it to stop
					time.Sleep(1 * time.Second)
					os.Remove(pidPath)

					// Re-launch with saved watch args
					execPath, _ := os.Executable()
					watchArgs := []string{"watch", "--daemon"}
					if argsData, err := os.ReadFile(watchArgsPath()); err == nil {
						var savedArgs []string
						if json.Unmarshal(argsData, &savedArgs) == nil && len(savedArgs) > 0 {
							// Ensure --daemon is present
							hasDaemon := false
							for _, a := range savedArgs {
								if a == "--daemon" || a == "-d" || a == "--background" {
									hasDaemon = true
								}
							}
							if !hasDaemon {
								savedArgs = append(savedArgs, "--daemon")
							}
							watchArgs = savedArgs
						}
					}
					newProc := exec.Command(execPath, watchArgs...)
					newProc.Stdout = os.Stdout
					newProc.Stderr = os.Stderr
					if err := newProc.Run(); err != nil {
						fmt.Fprintf(os.Stderr, "⚠ Could not restart daemon: %v\n", err)
						fmt.Fprintf(os.Stderr, "  Start manually: izerop watch <dir> --daemon\n")
					}
				}
			}
		}
	}
}

func formatSize(bytes int64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func printCommandHelp(cmd string) {
	help := map[string]string{
		"login": `izerop login

  Authenticate with an izerop server. Prompts for server URL and API token.
  Config is saved to ~/.config/izerop/config.json.

  Examples:
    izerop login
    izerop --server http://localhost:3000 login`,

		"status": `izerop status

  Show server connection, file/directory counts, storage usage, and sync cursor.

  Examples:
    izerop status
    izerop --server http://localhost:3000 status`,

		"sync": `izerop sync [<directory>] [options]

  Run a one-shot bidirectional sync between a local directory and the server.
  Downloads remote changes first, then uploads local changes.

  Options:
    --pull-only    Only download remote changes
    --push-only    Only upload local changes
    -v, --verbose  Show detailed output

  Ignore patterns:
    Create a .izeropignore file in the sync directory to skip files/dirs.
    Works like .gitignore — supports globs, directory patterns, and negation.

    Example .izeropignore:
      build/          # skip entire directory
      *.log           # skip by extension
      secret.env      # skip specific file
      !important.log  # un-ignore a file

  Examples:
    izerop sync                    # sync current directory
    izerop sync ~/izerop           # sync a specific directory
    izerop sync --pull-only        # download only
    izerop sync ~/izerop -v        # verbose output`,

		"watch": `izerop watch <subcommand|directory> [options]

  Watch a directory and sync continuously. Uses fsnotify for instant local
  change detection and periodic server polling for remote changes.

  Each profile runs its own independent watcher with separate PID and log files.
  You can run multiple profile watchers simultaneously.

  Subcommands:
    start [--all]    Start watcher daemon (all profiles with --all)
    stop [--all]     Stop watcher daemon (all profiles with --all)
    status           Show watcher status for all profiles
    help             Show this help

  Options (for direct watch):
    --interval N   Server poll interval in seconds (default: 30)
    -d, --daemon   Run in background (writes PID file)
    --log <path>   Log file path (default: ~/.config/izerop/profiles/<name>/watch.log)
    -v, --verbose  Log every poll tick, not just changes

  Examples:
    izerop watch                          # watch current dir (foreground)
    izerop watch ~/izerop --daemon        # run in background
    izerop watch --interval 10            # poll every 10s

    izerop watch start                    # start daemon for current profile
    izerop watch start --all              # start daemons for all profiles
    izerop watch stop                     # stop current profile watcher
    izerop watch stop --all               # stop all watchers
    izerop watch status                   # show all watcher statuses

  Multi-profile:
    izerop --profile default watch start       # start default watcher
    izerop --profile ranger watch start        # start ranger watcher
    izerop --profile ranger watch stop         # stop ranger only`,

		"client": `izerop client [subcommand]

  View or name this sync client. Each device gets a unique key on first use.
  The client name is shown in the file explorer so you know which device
  uploaded each file.

  Subcommands:
    (none)          Show current client info
    name <name>     Set a friendly name for this device
    register        Register/update this client with the server

  Examples:
    izerop client                          # show client info
    izerop client name "Patrick's Laptop"  # name this device
    izerop client name "Work Desktop"      # rename it`,

		"profile": `izerop profile <subcommand>

  Manage multiple profiles. Each profile has its own server, token, sync
  directory, and watcher. Set a default profile so you don't need --profile
  on every command.

  Subcommands:
    list              List all profiles (active profile marked with ★)
    add <name>        Create a new profile
    remove <name>     Delete a profile
    use <name>        Set the active (default) profile

  The active profile is used when no --profile flag is given.

  Config: ~/.config/izerop/profiles/<name>/config.json
  State:  ~/.config/izerop/profiles/<name>/sync-state.json

  Examples:
    izerop profile list                    # show all profiles
    izerop profile add ranger              # create "ranger" profile
    izerop --profile ranger login          # authenticate ranger
    izerop profile use ranger              # make ranger the default
    izerop sync                            # syncs using ranger (active)
    izerop --profile default sync          # explicitly use default
    izerop profile remove ranger           # delete ranger profile`,

		"logs": `izerop logs [options]

  View the watch daemon's log output.

  Options:
    -n, --tail N     Number of lines to show (default: 50)
    -f, --follow     Follow log output (like tail -f)
    --path <file>    Use a custom log file path

  Examples:
    izerop logs                   # last 50 lines
    izerop logs --tail 100        # last 100 lines
    izerop logs --follow          # tail -f style`,

		"reconcile": `izerop reconcile [<directory>] [options]

  Full reconciliation using the server manifest as source of truth.
  Compares every remote file against local files and resolves differences.

  - Remote files missing locally → download
  - Local files missing on remote (and previously tracked) → delete locally
  - Local files not on remote (untracked) → upload
  - Hash mismatch → server wins (local saved as .conflict if modified)

  Use --dry-run to preview changes without modifying anything.

  Options:
    -n, --dry-run  Preview what would change without doing it
    -v, --verbose  Show detailed output

  Examples:
    izerop reconcile                   # full reconcile of sync dir
    izerop reconcile --dry-run         # preview only
    izerop reconcile ~/izerop -v       # verbose, specific dir`,

		"push": `izerop push <file> [options]

  Upload a file to the server.

  Options:
    --dir <id>     Target directory ID
    --name <name>  Override the filename on the server
    --public       Make the file publicly accessible

  Examples:
    izerop push photo.jpg --dir abc123
    izerop push report.html --public
    izerop push IMG_001.jpg --dir abc123 --name vacation.jpg`,

		"visibility": `izerop visibility <file_id_or_name> --public | --private

  Set a file's visibility to public or private.
  Accepts a file ID or filename (searches all directories).

  Options:
    --public    Make the file publicly accessible
    --private   Make the file private (default)

  Examples:
    izerop visibility report.html --public
    izerop visibility abc12345 --private`,

		"conflicts": `izerop conflicts [options]

  List and resolve conflict files in the sync directory.

  When both local and remote versions of a file change simultaneously,
  the sync engine saves the other version as a .conflict file. This command
  helps you find and clean them up.

  Options:
    --clean          Remove conflict files (default: keep originals)
    --keep-local     Keep your local version, delete conflict copies (default)
    --keep-remote    Replace originals with the remote (conflict) version

  Examples:
    izerop conflicts                          # list all conflicts
    izerop conflicts --clean                  # delete all .conflict files
    izerop conflicts --clean --keep-remote    # use remote versions instead`,

		"url": `izerop url <file>

  Get the direct asset URL for a synced file. Looks up the file in your sync
  state first (fast), then falls back to searching by filename on the server.

  Output is just the URL — pipe-friendly for scripts.

  Examples:
    izerop url photo.jpg                      # from current directory
    izerop url ~/izerop/docs/readme.md        # absolute path
    izerop push photo.jpg && izerop url photo.jpg   # push then get URL`,

		"pull": `izerop pull <file-id> [options]

  Download a file by ID.

  Options:
    --out <path>   Save to a specific local path (default: auto-named)

  Examples:
    izerop pull abc123                   # auto-named from server
    izerop pull abc123 --out photo.jpg   # save to specific path`,

		"ls": `izerop ls [<directory-id>]

  List remote directories and files with names, sizes, timestamps, and IDs.

  Examples:
    izerop ls              # list all directories and files
    izerop ls abc123       # list files in a specific directory`,

		"mkdir": `izerop mkdir <name> [options]

  Create a remote directory.

  Options:
    --parent <id>  Parent directory ID (for subdirectories)

  Examples:
    izerop mkdir photos                        # top-level directory
    izerop mkdir thumbnails --parent abc123     # subdirectory`,

		"rm": `izerop rm <id> [options]

  Delete a file or directory (soft-delete on server).

  Options:
    --dir   Treat the ID as a directory (default: file)

  Examples:
    izerop rm abc123           # delete a file
    izerop rm abc123 --dir     # delete a directory`,

		"mv": `izerop mv <file-id> [options]

  Move or rename a file.

  Options:
    --name <name>  New filename
    --dir <id>     Move to a different directory

  Examples:
    izerop mv abc123 --name new-name.txt
    izerop mv abc123 --dir def456
    izerop mv abc123 --name new-name.txt --dir def456`,

		"update": `izerop update

  Self-update to the latest GitHub release. Downloads the correct binary
  for your OS and architecture, then replaces the current executable.

  Examples:
    izerop update`,

		"version": `izerop version

  Print the current version.`,
	}

	if h, ok := help[cmd]; ok {
		fmt.Println(h)
	} else {
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n", cmd)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	v := strings.TrimPrefix(version, "v")
	fmt.Printf(`izerop-cli v%s — file sync client for izerop

Usage:
  izerop <command> [options]

Commands:
  login       Authenticate with izerop server
  status      Show connection and sync status
  sync        Sync local directory with server
  reconcile   Full reconcile using server manifest (recovery/verification)
  watch       Watch and sync (fsnotify + polling, --daemon for background)
  logs        View watch daemon logs (--follow, --tail N)
  push        Upload files (--public, --encrypt, --expires, --password, --max-views)
  pull        Download a file from server (-o/--out <path>)
  encrypt     Encrypt a local file with AES-256-GCM (IZENC1, -o/--out <path>)
  decrypt     Decrypt an .izenc file locally (-o/--out <path>)
  url         Get the short URL for a file (--asset for direct asset URL)
  search      Search remote files, notes, and short codes
  versions    List version history for a file
  visibility  Set a file's public/private visibility (prints short URL)
  mcp         Start the stdio Model Context Protocol (MCP) server for AI agents
  drop        Manage Upload Drops (create, list, show, send, toggle, delete)
  conflicts   List and resolve conflict files
  ls          List remote files and directories
  rm          Delete a file or directory
  mv          Move/rename a file
  client      Name this device for sync tracking
  profile     Manage profiles (list, add, remove, use)
  update      Self-update to latest release
  version     Print version
  help        Show this help

Profile Commands:
  profile list                  List all profiles
  profile add <name> [opts]     Create a profile (--server, --token, --sync-dir)
  profile remove <name>         Delete a profile
  profile use <name>            Set active profile

Options:
  --server URL      Override server URL
  --profile NAME    Use a specific profile (default: active profile)

Environment:
  IZEROP_SERVER_URL   Override server URL
  IZEROP_TOKEN        Override API token
  IZEROP_SYNC_DIR     Override sync directory

Precedence: --server flag > env vars > config file

`, v)
}

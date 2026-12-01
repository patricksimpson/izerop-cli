package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/patricksimpson/izerop-cli/pkg/api"
	"github.com/patricksimpson/izerop-cli/pkg/config"
	izcrypto "github.com/patricksimpson/izerop-cli/pkg/crypto"
)

func cmdDrop(cfg *config.Config, serverOverride string) {
	if len(os.Args) < 3 {
		printDropUsage()
		os.Exit(1)
	}

	sub := os.Args[2]
	args := os.Args[3:]

	switch sub {
	case "create", "new":
		requireDropConfig(cfg)
		cmdDropCreate(cfg, args)
	case "list", "ls":
		requireDropConfig(cfg)
		cmdDropList(cfg, args)
	case "show", "info", "get":
		requireDropConfig(cfg)
		cmdDropShow(cfg, args)
	case "send", "upload":
		cmdDropSend(cfg, serverOverride, args)
	case "toggle", "pause", "resume":
		requireDropConfig(cfg)
		cmdDropToggle(cfg, args)
	case "delete", "rm":
		requireDropConfig(cfg)
		cmdDropDelete(cfg, args)
	case "help", "-h", "--help":
		printDropUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown drop subcommand: %s\n", sub)
		printDropUsage()
		os.Exit(1)
	}
}

func requireDropConfig(cfg *config.Config) {
	if cfg == nil {
		fmt.Fprintf(os.Stderr, "Not logged in. Run 'izerop login' to configure.\n")
		os.Exit(1)
	}
}

func printDropUsage() {
	fmt.Println(`Usage: izerop drop <subcommand> [options]

Subcommands:
  create <title> [opts]             Create an Upload Drop link (defaults to /root/drops/<title>)
  list [--json]                     List your Upload Drops
  show <code-or-id> [--json]        Show drop details and received files
  send <code-or-url> <file> [opts]  Upload a file to any Upload Drop (no login required)
  toggle <code-or-id>               Pause, resume, or reopen a drop
  delete <code-or-id>               Delete a drop link (keeps uploaded files)

Create Options:
  --dir <id-or-path>        Parent/destination directory (UUID or path like /root/drops)
  --no-subfolder            Upload directly into destination folder instead of creating a subfolder
  --subfolder-name <name>   Custom subfolder name (defaults to drop title)
  --expires <dur|never>     Expiry duration (e.g. 1h, 24h, 7d, 30d, never)
  --max-file-mb <N>         Max file size in MB
  --max-total-mb <N>        Total folder cap in MB
  --password <pw>           Optional drop password (Pro)
  --single-use              Close after first upload & scrub on download (Premium)
  --encrypt                 Require client-side IZENC1 E2EE encryption (Pro)
  --no-notify               Disable upload notifications
  --json                    Print JSON output

Send Options:
  --name <filename>         Override uploaded filename
  --password <pw>           Drop password if protected
  --encrypt                 Encrypt locally with AES-256-GCM (IZENC1) before sending
  --passphrase <pass>       Custom encryption passphrase (with --encrypt; auto-generated if omitted)
  --json                    Print JSON output`)
}

func cmdDropCreate(cfg *config.Config, args []string) {
	var (
		titleParts     []string
		dirSpec        string
		noSubfolder    bool
		subfolderName  string
		expires        string
		maxFileMB      int
		maxTotalMB     int
		password       string
		singleUse      bool
		requireEncrypt bool
		noNotify       bool
		jsonOut        bool
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--dir" && i+1 < len(args):
			i++
			dirSpec = args[i]
		case strings.HasPrefix(arg, "--dir="):
			dirSpec = strings.TrimPrefix(arg, "--dir=")
		case arg == "--no-subfolder":
			noSubfolder = true
		case arg == "--subfolder-name" && i+1 < len(args):
			i++
			subfolderName = args[i]
		case strings.HasPrefix(arg, "--subfolder-name="):
			subfolderName = strings.TrimPrefix(arg, "--subfolder-name=")
		case (arg == "--expires" || arg == "-e") && i+1 < len(args):
			i++
			expires = args[i]
		case strings.HasPrefix(arg, "--expires="):
			expires = strings.TrimPrefix(arg, "--expires=")
		case arg == "--max-file-mb" && i+1 < len(args):
			i++
			v, err := strconv.Atoi(args[i])
			if err != nil || v <= 0 {
				fmt.Fprintf(os.Stderr, "Invalid --max-file-mb: %s\n", args[i])
				os.Exit(1)
			}
			maxFileMB = v
		case arg == "--max-total-mb" && i+1 < len(args):
			i++
			v, err := strconv.Atoi(args[i])
			if err != nil || v <= 0 {
				fmt.Fprintf(os.Stderr, "Invalid --max-total-mb: %s\n", args[i])
				os.Exit(1)
			}
			maxTotalMB = v
		case (arg == "--password" || arg == "-p") && i+1 < len(args):
			i++
			password = args[i]
		case strings.HasPrefix(arg, "--password="):
			password = strings.TrimPrefix(arg, "--password=")
		case arg == "--single-use":
			singleUse = true
		case arg == "--encrypt" || arg == "--require-encryption":
			requireEncrypt = true
		case arg == "--no-notify":
			noNotify = true
		case arg == "--json":
			jsonOut = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(os.Stderr, "Unknown flag: %s\n", arg)
			os.Exit(1)
		default:
			titleParts = append(titleParts, arg)
		}
	}

	title := strings.TrimSpace(strings.Join(titleParts, " "))
	if title == "" {
		fmt.Fprintf(os.Stderr, "Usage: izerop drop create <title> [options]\n")
		os.Exit(1)
	}

	client := newClient(cfg)
	req := api.CreateDropRequest{
		Title:             title,
		SubfolderName:     subfolderName,
		MaxFileSizeMB:     maxFileMB,
		MaxTotalMB:        maxTotalMB,
		Password:          password,
		SingleUse:         singleUse,
		RequireEncryption: requireEncrypt,
	}

	if dirSpec != "" {
		dirID, err := resolveRemoteDirID(client, dirSpec)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Directory error: %v\n", err)
			os.Exit(1)
		}
		req.DirectoryID = dirID
	}

	if noSubfolder {
		f := false
		req.CreateSubfolder = &f
	} else if subfolderName != "" {
		t := true
		req.CreateSubfolder = &t
	}

	if noNotify {
		f := false
		req.NotifyOnUpload = &f
	}

	if expires != "" {
		if strings.EqualFold(strings.TrimSpace(expires), "never") {
			req.ExpiresIn = "never"
		} else {
			secs, err := parseDurationSeconds(expires)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Invalid --expires value: %v\n", err)
				os.Exit(1)
			}
			req.ExpiresIn = strconv.Itoa(secs)
		}
	}

	drop, err := client.CreateDrop(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create drop: %v\n", err)
		os.Exit(1)
	}

	if jsonOut {
		b, _ := json.MarshalIndent(drop, "", "  ")
		fmt.Println(string(b))
		return
	}

	fmt.Printf("📥 Created Upload Drop: %s\n", drop.Title)
	fmt.Printf("🔗 URL:        %s\n", drop.PublicURL)
	fmt.Printf("📤 Upload API: %s\n", drop.UploadURL)
	fmt.Printf("📁 Folder:     %s\n", drop.DirectoryPath)
	fmt.Printf("🔑 Code:       %s\n", drop.Code)
}

func cmdDropList(cfg *config.Config, args []string) {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}

	client := newClient(cfg)
	drops, err := client.ListDrops()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to list drops: %v\n", err)
		os.Exit(1)
	}

	if jsonOut {
		b, _ := json.MarshalIndent(drops, "", "  ")
		fmt.Println(string(b))
		return
	}

	if len(drops) == 0 {
		fmt.Println("No upload drops yet. Create one with: izerop drop create \"My Drop\"")
		return
	}

	for _, d := range drops {
		flags := []string{d.Status}
		if d.SingleUse {
			flags = append(flags, "single-use")
		}
		if d.RequireEncryption {
			flags = append(flags, "E2EE")
		}
		if d.PasswordProtected {
			flags = append(flags, "password")
		}
		fmt.Printf("%-10s %-28s %-28s %3d uploads  [%s]  %s\n",
			d.Code, d.Title, d.DirectoryPath, d.UploadsCount, strings.Join(flags, ", "), d.PublicURL)
	}
}

func cmdDropShow(cfg *config.Config, args []string) {
	jsonOut := false
	var idOrCode string
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		} else if !strings.HasPrefix(a, "-") && idOrCode == "" {
			idOrCode = a
		}
	}
	if idOrCode == "" {
		fmt.Fprintf(os.Stderr, "Usage: izerop drop show <code-or-id> [--json]\n")
		os.Exit(1)
	}

	client := newClient(cfg)
	drop, files, err := client.GetDrop(idOrCode)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to fetch drop: %v\n", err)
		os.Exit(1)
	}

	if jsonOut {
		b, _ := json.MarshalIndent(map[string]interface{}{
			"drop":  drop,
			"files": files,
		}, "", "  ")
		fmt.Println(string(b))
		return
	}

	fmt.Printf("📥 %s (%s)\n", drop.Title, drop.Status)
	fmt.Printf("   Code:       %s\n", drop.Code)
	fmt.Printf("   URL:        %s\n", drop.PublicURL)
	fmt.Printf("   Folder:     %s (%s)\n", drop.DirectoryPath, drop.DirectoryID)
	fmt.Printf("   Uploads:    %d (scrubbed: %d)\n", drop.UploadsCount, drop.ScrubbedCount)
	if len(files) == 0 {
		fmt.Println("   Files:      (none)")
		return
	}
	fmt.Printf("   Files (%d):\n", len(files))
	for _, f := range files {
		enc := ""
		if f.ClientEncrypted {
			enc = " [E2EE]"
		}
		burn := ""
		if f.BurnAfterDownload {
			burn = " [burn-after-download]"
		}
		fmt.Printf("     - %-32s %8s  id=%s%s%s\n", f.Name, formatSize(f.Size), f.ID, enc, burn)
	}
}

func cmdDropSend(cfg *config.Config, serverOverride string, args []string) {
	var (
		positional []string
		remoteName string
		password   string
		encrypt    bool
		passphrase string
		jsonOut    bool
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--name" && i+1 < len(args):
			i++
			remoteName = args[i]
		case strings.HasPrefix(arg, "--name="):
			remoteName = strings.TrimPrefix(arg, "--name=")
		case (arg == "--password" || arg == "-p") && i+1 < len(args):
			i++
			password = args[i]
		case strings.HasPrefix(arg, "--password="):
			password = strings.TrimPrefix(arg, "--password=")
		case arg == "--encrypt":
			encrypt = true
		case arg == "--passphrase" && i+1 < len(args):
			i++
			passphrase = args[i]
			encrypt = true
		case strings.HasPrefix(arg, "--passphrase="):
			passphrase = strings.TrimPrefix(arg, "--passphrase=")
			encrypt = true
		case arg == "--json":
			jsonOut = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(os.Stderr, "Unknown flag: %s\n", arg)
			os.Exit(1)
		default:
			positional = append(positional, arg)
		}
	}

	if len(positional) < 2 {
		fmt.Fprintf(os.Stderr, "Usage: izerop drop send <code-or-url> <file> [options]\n")
		os.Exit(1)
	}

	codeOrURL := positional[0]
	filePath := positional[1]

	baseURL := serverOverride
	if baseURL == "" && cfg != nil {
		baseURL = cfg.ServerURL
	}
	if baseURL == "" {
		baseURL = "https://izerop.com"
	}

	uploadPath := filePath
	uploadName := remoteName
	if uploadName == "" {
		uploadName = filepath.Base(filePath)
	}

	var generatedPassphrase string
	if encrypt {
		if passphrase == "" {
			var err error
			passphrase, err = izcrypto.GeneratePassphrase()
			if err != nil {
				fmt.Fprintf(os.Stderr, "Failed to generate passphrase: %v\n", err)
				os.Exit(1)
			}
			generatedPassphrase = passphrase
		}
		tmpFile, err := os.CreateTemp("", "izerop-drop-enc-*.izenc")
		if err != nil {
			fmt.Fprintf(os.Stderr, "Failed to create temp file: %v\n", err)
			os.Exit(1)
		}
		tmpPath := tmpFile.Name()
		tmpFile.Close()
		defer os.Remove(tmpPath)

		if err := izcrypto.EncryptFile(filePath, tmpPath, passphrase); err != nil {
			fmt.Fprintf(os.Stderr, "Encryption failed: %v\n", err)
			os.Exit(1)
		}
		uploadPath = tmpPath
		if !strings.HasSuffix(strings.ToLower(uploadName), ".izenc") {
			uploadName += ".izenc"
		}
	}

	client := api.NewClient(baseURL, "")
	res, err := client.UploadToDrop(codeOrURL, uploadPath, uploadName, password, encrypt)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Drop upload failed: %v\n", err)
		os.Exit(1)
	}
	if generatedPassphrase != "" {
		res.Passphrase = generatedPassphrase
	}

	if jsonOut {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return
	}

	fmt.Printf("✅ Uploaded to drop (%s)\n", formatSize(res.Size))
	if res.Name != "" {
		fmt.Printf("   File: %s\n", res.Name)
	}
	if res.Encrypted {
		fmt.Println("   Mode: End-to-End Encrypted (IZENC1)")
		if generatedPassphrase != "" {
			fmt.Printf("   Passphrase (share securely with receiver): %s\n", generatedPassphrase)
		}
	}
	if res.Closed {
		fmt.Println("   Note: Single-use drop is now closed.")
	}
}

func cmdDropToggle(cfg *config.Config, args []string) {
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "Usage: izerop drop toggle <code-or-id>\n")
		os.Exit(1)
	}
	client := newClient(cfg)
	drop, err := client.ToggleDrop(args[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to toggle drop: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("📥 %s (%s) is now %s\n", drop.Title, drop.Code, drop.Status)
}

func cmdDropDelete(cfg *config.Config, args []string) {
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "Usage: izerop drop delete <code-or-id>\n")
		os.Exit(1)
	}
	client := newClient(cfg)
	if err := client.DeleteDrop(args[0]); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to delete drop: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("🗑️  Deleted upload drop %s\n", args[0])
}

func resolveRemoteDirID(client *api.Client, spec string) (string, error) {
	trimmed := strings.TrimSpace(spec)
	// Looks like a UUID -> pass through directly
	if len(trimmed) == 36 && strings.Count(trimmed, "-") == 4 {
		return trimmed, nil
	}
	dirs, err := client.ListDirectories()
	if err != nil {
		return "", err
	}
	want := "/" + strings.Trim(trimmed, "/")
	for _, d := range dirs {
		if strings.EqualFold(d.Path, want) || strings.EqualFold(d.Path, "/root"+want) || strings.EqualFold(d.Name, trimmed) {
			return d.ID, nil
		}
	}
	return "", fmt.Errorf("folder not found: %s", spec)
}

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/patricksimpson/izerop-cli/pkg/api"
	"github.com/patricksimpson/izerop-cli/pkg/config"
)

func cmdImport(cfg *config.Config) {
	args := os.Args[2:]
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		printImportUsage()
		return
	}

	var targetURL string
	var dirArg string
	var nameArg string
	var expiresArg string
	var publicFlag bool
	var privateFlag bool
	var renderFlag bool
	var jsonOut bool

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--public" || arg == "-p":
			publicFlag = true
		case arg == "--private":
			privateFlag = true
		case arg == "--render" || arg == "--render-js" || arg == "-r":
			renderFlag = true
		case arg == "--json":
			jsonOut = true
		case arg == "--dir" && i+1 < len(args):
			i++
			dirArg = args[i]
		case strings.HasPrefix(arg, "--dir="):
			dirArg = strings.TrimPrefix(arg, "--dir=")
		case arg == "--name" && i+1 < len(args):
			i++
			nameArg = args[i]
		case strings.HasPrefix(arg, "--name="):
			nameArg = strings.TrimPrefix(arg, "--name=")
		case arg == "--expires" && i+1 < len(args):
			i++
			expiresArg = args[i]
		case strings.HasPrefix(arg, "--expires="):
			expiresArg = strings.TrimPrefix(arg, "--expires=")
		case !strings.HasPrefix(arg, "-") && targetURL == "":
			targetURL = arg
		default:
			fmt.Fprintf(os.Stderr, "Unknown option: %s\n", arg)
			os.Exit(1)
		}
	}

	if strings.TrimSpace(targetURL) == "" {
		fmt.Fprintln(os.Stderr, "Error: URL is required. Usage: izerop import <url> [--name <file>] [--dir <folder>] [--public]")
		os.Exit(1)
	}

	client := api.NewClient(cfg.ServerURL, cfg.Token)

	dirID := strings.TrimSpace(dirArg)
	if dirID != "" {
		if resolved, err := resolveDirectoryIDByNameOrID(client, dirID); err == nil && resolved != "" {
			dirID = resolved
		}
	}

	req := api.ImportURLRequest{
		URL:         strings.TrimSpace(targetURL),
		DirectoryID: dirID,
		Name:        strings.TrimSpace(nameArg),
		RenderJS:    renderFlag,
	}
	if publicFlag {
		t := true
		req.Public = &t
	} else if privateFlag {
		f := false
		req.Public = &f
	}
	if expiresArg != "" {
		secs, err := parseDurationSeconds(expiresArg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		req.ExpiresIn = secs
	}

	if !jsonOut {
		fmt.Printf("Importing %s...\n", targetURL)
	}

	file, err := client.ImportURL(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Import failed: %v\n", err)
		os.Exit(1)
	}

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(file)
		return
	}

	vis := "🔒 private"
	if file.Public {
		vis = "🌐 public"
	}
	shortID := file.ID
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	fmt.Printf("✅ Imported: %s (%s, %d bytes) %s\n", file.Name, shortID, file.Size, vis)
	if file.Public && file.ShortURL != "" {
		fmt.Printf("🔗 %s\n", file.ShortURL)
	} else {
		fmt.Printf("📄 %s/user_files/%s\n", strings.TrimRight(cfg.ServerURL, "/"), file.ID)
	}
}

func resolveDirectoryIDByNameOrID(client *api.Client, input string) (string, error) {
	dirs, err := client.ListDirectories()
	if err != nil {
		return input, err
	}
	needle := strings.Trim(strings.ToLower(strings.TrimSpace(input)), "/")
	for _, d := range dirs {
		if strings.EqualFold(d.ID, input) {
			return d.ID, nil
		}
	}
	for _, d := range dirs {
		if strings.ToLower(d.Name) == needle || strings.Trim(strings.ToLower(d.Path), "/") == needle {
			return d.ID, nil
		}
	}
	return input, nil
}

func printImportUsage() {
	fmt.Println(`Usage: izerop import <url> [options]

Clone a remote URL (.html, .md, .txt, .pdf, image, etc.) directly into your izerop storage.

Options:
  --name <filename>   Override the saved filename
  --dir <id|name>     Destination folder ID, name, or path (defaults to /root)
  --public, -p        Make the imported file public with a /s/<code> short link
  --private           Keep the imported file private
  --render, -r        Render JavaScript with headless Chromium before saving HTML (for SPAs)
  --expires <dur>     Public link expiry (e.g. 1h, 24h, 7d, 30d)
  --json              Output JSON response`)
}

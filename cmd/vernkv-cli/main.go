// Interactive REPL terminal client (vernkv-cli) for opening databases, managing KV/TTL/batch operations, backups, credentials, and .config files.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chzyer/readline"
	"github.com/ver1619/VERN_KV/engine"
	"github.com/ver1619/VERN_KV/sstable"
)

var (
	db              *engine.DB
	isOpen          bool
	inBatch         bool
	currentBatch    *engine.WriteBatch
	openPath        string // Track the opened DB path for prompt display
	startTime       time.Time
	configBuffer    []string
	isEditingConfig bool
)

// ANSI color codes for CLI styling.
const (
	ColorReset  = "\033[0m"
	ColorRed    = "\033[31m"
	ColorGreen  = "\033[32m"
	ColorYellow = "\033[33m"
	ColorBlue   = "\033[34m"
	ColorCyan   = "\033[36m"
)

func main() {
	// Catch interrupt signals for graceful shutdown.
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-c
		fmt.Println("\nCaught signal, shutting down...")
		if isOpen && db != nil {
			db.Close()
		}
		os.Exit(0)
	}()

	// CLI startup sequence.
	fmt.Println("Starting VernKV CLI...")
	fmt.Println("Initializing environment...")
	fmt.Println("Preparing storage runtime...")
	fmt.Println("CLI ready.")
	fmt.Println("")
	fmt.Println("Type HELP for available commands.")
	runSimpleInputLoop()
}



func getCLIHistoryPath() string {
	if isOpen && openPath != "" {
		vaultDir := engine.GetVaultPath(openPath)
		_ = os.MkdirAll(vaultDir, 0700)
		return filepath.Join(vaultDir, ".vernkv_history")
	}

	// Offline history (stored in user home .vernkv to prevent creating ./kv_vault in local workspace)
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		homeDir = os.TempDir()
	}
	vaultDir := filepath.Join(homeDir, ".vernkv", "kv_vault")
	_ = os.MkdirAll(vaultDir, 0700)
	return filepath.Join(vaultDir, ".vernkv_history")
}

func runSimpleInputLoop() {
	rl, err := readline.NewEx(&readline.Config{
		Prompt:          buildPrompt(),
		HistoryFile:     getCLIHistoryPath(),
		AutoComplete:    nil,
		InterruptPrompt: "^C",
		EOFPrompt:       "exit",
	})
	if err != nil {
		fmt.Printf("Warning: Failed to initialize readline (%v). Falling back to basic scanner.\n", err)
		runFallbackScannerLoop()
		return
	}
	defer rl.Close()

	defer func() {
		if isOpen && db != nil {
			db.Close()
		}
	}()

	for {
		rl.SetHistoryPath(getCLIHistoryPath())
		rl.SetPrompt(buildPrompt())
		line, err := rl.Readline()

		if err == readline.ErrInterrupt { // Ctrl-C
			if len(line) == 0 {
				break
			} else {
				continue
			}
		} else if err != nil { // EOF (Ctrl-D) or other error
			break
		}

		line = strings.TrimSpace(line)
		if strings.ToUpper(line) == "EXIT" {
			fmt.Println("Shutting down...")
			if isOpen && db != nil {
				db.Close()
				db = nil
				isOpen = false
			}
			os.Exit(0)
		}
		if line != "" {
			handleCommand(line)
		}
	}
}

func runFallbackScannerLoop() {
	defer func() {
		if isOpen && db != nil {
			db.Close()
		}
	}()

	scanner := bufio.NewScanner(os.Stdin)
	printPrompt()
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.ToUpper(line) == "EXIT" {
			fmt.Println("Shutting down...")
			if isOpen && db != nil {
				db.Close()
				db = nil
				isOpen = false
			}
			os.Exit(0)
		}
		if line != "" {
			handleCommand(line)
		}
		printPrompt()
	}
}

// Build the dynamic prompt string based on current state.
func buildPrompt() string {
	if isEditingConfig {
		return fmt.Sprintf("%s(VERN: EDITING .config) > %s ", ColorYellow, ColorReset)
	}
	if !isOpen {
		return fmt.Sprintf("[%sVERN%s](%soffline%s)> ", ColorBlue, ColorReset, ColorRed, ColorReset)
	}
	if inBatch {
		return fmt.Sprintf("[%sVERN%s](%s%s%s | BATCH)> ", ColorBlue, ColorReset, ColorGreen, openPath, ColorReset)
	}
	return fmt.Sprintf("[%sVERN%s](%s%s%s)> ", ColorBlue, ColorReset, ColorGreen, openPath, ColorReset)
}

func printPrompt() {
	fmt.Print(buildPrompt())
}


func printError(msg string) {
	fmt.Printf("%s%s%s\n", ColorRed, msg, ColorReset)
}

func printSuccess(msg string) {
	fmt.Printf("%s%s%s\n", ColorBlue, msg, ColorReset)
}

func printInfo(msg string) {
	fmt.Printf("%s%s%s\n", ColorGreen, msg, ColorReset)
}

func handleCommand(line string) {
	// Parse input command and arguments.
	parts := strings.Fields(line)
	if len(parts) == 0 {
		return
	}

	cmd := strings.ToUpper(parts[0])
	cmdFull := strings.ToUpper(strings.TrimSpace(line))

	// Edit mode commands
	if isEditingConfig {
		switch cmdFull {
		case "SAVE .CONFIG", "SAVE":
			execConfigSave()
		case "CANCEL .CONFIG", "CANCEL":
			execConfigCancel()
		case "VIEW .CONFIG", "VIEW":
			execConfigView()
		default:
			if cmd == "HELP" {
				execConfigHelp(parts)
			} else {
				handleConfigEditLine(line)
			}
		}
		return
	}

	switch cmd {
	case "OPEN":
		execOpen(parts)
	case "CLOSE":
		execClose()
	case "SET":
		execSetCredential(line, parts)
	case "SHOW":
		if len(parts) > 1 && (strings.ToUpper(parts[1]) == "DB" || strings.ToUpper(parts[1]) == "DATABASES") {
			execShowDB()
		} else {
			printError("[ERROR] Usage: SHOW DB")
		}
	case "PUT":
		execPut(line, parts)
	case "PUTEX":
		execPutEx(line, parts)
	case "GET":
		execGet(parts)
	case "DELETE":
		execDelete(parts)
	case "SCAN":
		execScan(parts)
	case "HELP":
		execHelp(parts)
	case "CLEAR":
		execClear()
	case "BATCH":
		execBatch()
	case "END":
		execEnd()
	case "STATS":
		execStats(parts)
	case "COUNT":
		execCount(parts)
	case "COMPACT":
		execCompact()
	case "DUMP":
		execDump(parts)
	case "RESTORE":
		execRestore(parts)
	case "VIEW":
		if len(parts) > 1 && strings.ToUpper(parts[1]) == ".CONFIG" {
			execConfigView()
		} else {
			printError("[ERROR] Usage: VIEW .config")
		}
	case "EDIT":
		if len(parts) > 1 && strings.ToUpper(parts[1]) == ".CONFIG" {
			execConfigEdit()
		} else {
			printError("[ERROR] Usage: EDIT .config")
		}
	case "SAVE":
		if len(parts) > 1 && strings.ToUpper(parts[1]) == ".CONFIG" {
			execConfigSave()
		} else {
			printError("[ERROR] Usage: SAVE .config")
		}
	case "CANCEL":
		if len(parts) > 1 && strings.ToUpper(parts[1]) == ".CONFIG" {
			execConfigCancel()
		} else {
			printError("[ERROR] Usage: CANCEL .config")
		}
	case "EXIT":
		execExit()
	default:
		printError(fmt.Sprintf("[ERROR] Syntax Error: Unknown command '%s'", cmd))
		fmt.Printf("Type HELP to see available commands.\n")
	}
}

func execClose() {
	if !isOpen {
		printInfo("[INFO] Already offline.")
		return
	}
	_ = db.Close()
	db = nil
	isOpen = false
	openPath = ""
	inBatch = false
	currentBatch = nil
	printSuccess("OK")
}

func execOpen(parts []string) {
	if len(parts) < 2 {
		printError("[ERROR] Syntax Error: Path argument required.")
		fmt.Printf("%sUsage:%s OPEN <path>\n", ColorRed, ColorReset)
		return
	}
	path := parts[1]
	if path == "" || path == "\"\"" {
		printError("[ERROR] Syntax Error: Invalid path.")
		fmt.Printf("%sUsage:%s OPEN <path>\n", ColorRed, ColorReset)
		return
	}

	// Authentication challenge BEFORE closing current DB or opening target engine.
	vaultDir := engine.GetVaultPath(path)
	if engine.HasCredentials(vaultDir) {
		if !challengeAuth(vaultDir) {
			printError("Access Denied")
			return
		}
		printSuccess("Access Granted")
	}

	if isOpen && db != nil {
		_ = db.Close()
		db = nil
		isOpen = false
		openPath = ""
		inBatch = false
		currentBatch = nil
	}

	fmt.Printf("Opening database at %s\n", path)

	if err := os.MkdirAll(path, 0700); err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: Cannot create database directory (%v)", err))
		return
	}

	fmt.Println("Initializing storage engine...")
	var err error
	db, err = engine.Open(path)
	if err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: Failed to open database: %v", err))
		return
	}

	isOpen = true
	openPath = path
	startTime = time.Now()
	fmt.Println("Server is ready.")
}

// promptInput reads a visible line of input with a custom prompt.
func promptInput(prompt string) string {
	fmt.Print(prompt)
	scanner := bufio.NewScanner(os.Stdin)
	if scanner.Scan() {
		return strings.TrimSpace(scanner.Text())
	}
	return ""
}

// promptPassword reads a password with masked input (characters hidden).
func promptPassword(prompt string) string {
	cfg := &readline.Config{
		Prompt:            prompt,
		EnableMask:        true,
		MaskRune:          '*',
		InterruptPrompt:   "^C",
		ForceUseInteractive: true,
	}
	rl, err := readline.NewEx(cfg)
	if err != nil {
		// Fallback to plain scanner if readline fails
		return promptInput(prompt)
	}
	defer rl.Close()

	line, err := rl.Readline()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(line)
}

// challengeAuth prompts for username and password, validates against stored credentials.
func challengeAuth(vaultDir string) bool {
	creds, err := engine.LoadCredentials(vaultDir)
	if err != nil {
		printError(fmt.Sprintf("[ERROR] Failed to load credentials: %v", err))
		return false
	}
	if creds == nil {
		return true // No credentials set
	}

	username := promptInput("Provide user_name: ")
	password := promptPassword("Provide password: ")

	if username != creds.Username {
		return false
	}
	if !engine.VerifyPassword(password, creds.PasswordHash) {
		return false
	}
	return true
}

// execSetCredential handles SET user: <username> and SET passwd: <password>
func execSetCredential(line string, parts []string) {
	if !ensureOpen() {
		return
	}
	if len(parts) < 2 {
		printError("[ERROR] Usage: SET user: <username> OR SET passwd: <password>")
		return
	}

	// Normalize: "SET user: admin" or "SET user:admin"
	field := strings.ToLower(strings.TrimSuffix(parts[1], ":"))
	if field != "user" && field != "passwd" {
		printError("[ERROR] Usage: SET user: <username> OR SET passwd: <password>")
		return
	}

	// Extract value — everything after the colon
	var value string
	colonIdx := strings.Index(line, ":")
	if colonIdx >= 0 && colonIdx+1 < len(line) {
		value = strings.TrimSpace(line[colonIdx+1:])
	}
	if len(parts) >= 3 && value == "" {
		value = parts[2]
	}

	if value == "" {
		if field == "user" {
			printError("[ERROR] Usage: SET user: <username>")
		} else {
			printError("[ERROR] Usage: SET passwd: <password>")
		}
		return
	}

	vaultDir := engine.GetVaultPath(openPath)
	_ = os.MkdirAll(vaultDir, 0700)

	// Load existing credentials (or create new)
	creds, err := engine.LoadCredentials(vaultDir)
	if err != nil {
		printError(fmt.Sprintf("[ERROR] Failed to load credentials: %v", err))
		return
	}
	if creds == nil {
		creds = &engine.Credentials{}
	}

	switch field {
	case "user":
		if creds.PasswordHash != "" {
			currentPw := promptPassword("Provide current password: ")
			if !engine.VerifyPassword(currentPw, creds.PasswordHash) {
				printError("[ERROR] Current password is incorrect. Username not changed.")
				return
			}
		}
		creds.Username = value
		if err := engine.SaveCredentials(vaultDir, creds); err != nil {
			printError(fmt.Sprintf("[ERROR] Failed to save credentials: %v", err))
			return
		}
		printSuccess("User set")

	case "passwd":
		// If credentials already exist with a password, require current password first
		if creds.PasswordHash != "" {
			currentPw := promptPassword("Provide current password: ")
			if !engine.VerifyPassword(currentPw, creds.PasswordHash) {
				printError("[ERROR] Current password is incorrect. Password not changed.")
				return
			}
		}
		creds.PasswordHash = engine.HashPassword(value)
		if err := engine.SaveCredentials(vaultDir, creds); err != nil {
			printError(fmt.Sprintf("[ERROR] Failed to save credentials: %v", err))
			return
		}
		printSuccess("Password set")
	}
}

// execShowDB displays available databases in the current working directory
func execShowDB() {
	cwd, err := os.Getwd()
	if err != nil {
		printError(fmt.Sprintf("[ERROR] Failed to read current directory: %v", err))
		return
	}

	entries, err := os.ReadDir(cwd)
	if err != nil {
		printError(fmt.Sprintf("[ERROR] Failed to read directory contents: %v", err))
		return
	}

	var databases []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirName := entry.Name()
			if _, err := os.Stat(filepath.Join(cwd, dirName, "MANIFEST")); err == nil {
				databases = append(databases, dirName)
			} else if _, err := os.Stat(filepath.Join(cwd, dirName, "kv_vault")); err == nil {
				databases = append(databases, dirName)
			}
		}
	}

	if len(databases) == 0 {
		printInfo("[INFO] No databases found")
		return
	}

	fmt.Printf("\n%sAvailable Databases:%s\n", ColorCyan, ColorReset)
	for _, dbName := range databases {
		if dbName == openPath && isOpen {
			fmt.Printf("  * %s%s%s (active)\n", ColorGreen, dbName, ColorReset)
		} else {
			fmt.Printf("  - %s\n", dbName)
		}
	}
	fmt.Println()
}

func execPut(line string, parts []string) {
	if !ensureOpen() {
		return
	}

	if len(parts) < 2 {
		printError("[ERROR] Syntax Error: Missing key argument.")
		fmt.Printf("%sUsage:%s PUT <key> <value>\n", ColorRed, ColorReset)
		return
	}

	key := parts[1]

	if len(parts) < 3 {
		printError("[ERROR] Syntax Error: Missing value argument.")
		fmt.Printf("%sUsage:%s PUT <key> <value>\n", ColorRed, ColorReset)
		return
	}

	// Extract value while preserving spaces.

	rest := strings.TrimSpace(line[len(parts[0]):]) // remove PUT
	rest = strings.TrimSpace(rest[len(parts[1]):])  // remove Key

	value := rest

	if value == "" {
		printError("[ERROR] Syntax Error: Missing value argument.")
		fmt.Printf("%sUsage:%s PUT <key> <value>\n", ColorRed, ColorReset)
		return
	}

	// Value is treated as an opaque byte slice.
	if inBatch {
		currentBatch.Put([]byte(key), []byte(value))
		printSuccess("QUEUED")
		return
	}

	err := db.Put([]byte(key), []byte(value))
	if err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: Write failed (%v)", err))
		return
	}
	printSuccess("OK")
}

func execGet(parts []string) {
	if !ensureOpen() {
		return
	}
	if len(parts) < 2 {
		printError("[ERROR] Syntax Error: Missing key argument.")
		fmt.Printf("%sUsage:%s GET <key1> [key2 ...]\n", ColorRed, ColorReset)
		return
	}

	if len(parts) == 2 {
		val, err := db.Get([]byte(parts[1]))
		if err == engine.ErrNotFound {
			fmt.Println("NOT FOUND")
			return
		}
		if err != nil {
			printError(fmt.Sprintf("[ERROR] System Error: Read failed (%v)", err))
			return
		}
		fmt.Println(string(val))
		return
	}

	for _, key := range parts[1:] {
		val, err := db.Get([]byte(key))
		if err == engine.ErrNotFound {
			fmt.Printf("%-20s NOT FOUND\n", key)
		} else if err != nil {
			fmt.Printf("%-20s ERROR: %v\n", key, err)
		} else {
			fmt.Printf("%-20s %s\n", key, string(val))
		}
	}
}

func execDelete(parts []string) {
	if len(parts) < 2 {
		printError("[ERROR] Syntax Error: Missing database or key argument.")
		fmt.Printf("%sUsage:%s DELETE DB <db_name> OR DELETE <key1> [key2 ...]\n", ColorRed, ColorReset)
		return
	}

	// Check if this is a DELETE DB command
	if strings.ToUpper(parts[1]) == "DB" {
		if len(parts) < 3 {
			printError("[ERROR] Syntax Error: Missing database name.")
			fmt.Printf("%sUsage:%s DELETE DB <db_name>\n", ColorRed, ColorReset)
			return
		}
		target := parts[2]

		// If it has enforced permissions, load credentials and verify password.
		vaultDir := engine.GetVaultPath(target)
		if engine.HasCredentials(vaultDir) {
			creds, err := engine.LoadCredentials(vaultDir)
			if err != nil {
				printError(fmt.Sprintf("[ERROR] Failed to load credentials: %v", err))
				return
			}
			if creds != nil && creds.PasswordHash != "" {
				pwd := promptPassword("Provide password: ")
				if !engine.VerifyPassword(pwd, creds.PasswordHash) {
					printError("Access Denied: Incorrect password.")
					return
				}
			}
		}

		// Close if it is currently open
		if target == openPath && isOpen {
			db.Close()
			db = nil
			isOpen = false
			openPath = ""
			inBatch = false
		}

		// Delete directory
		err := os.RemoveAll(target)
		if err != nil {
			printError(fmt.Sprintf("[ERROR] System Error: Failed to delete DB (%v)", err))
			return
		}
		printSuccess("DELETE DB")
		return
	}

	if !ensureOpen() {
		return
	}

	keys := parts[1:]
	if inBatch {
		for _, k := range keys {
			currentBatch.Delete([]byte(k))
		}
		printSuccess("QUEUED")
		return
	}

	if len(keys) == 1 {
		if err := db.Delete([]byte(keys[0])); err != nil {
			printError(fmt.Sprintf("[ERROR] System Error: Delete failed (%v)", err))
			return
		}
		printSuccess("OK")
		return
	}

	batch := engine.NewWriteBatch()
	for _, k := range keys {
		batch.Delete([]byte(k))
	}
	if err := db.CommitBatch(batch); err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: Delete failed (%v)", err))
		return
	}
	printSuccess(fmt.Sprintf("OK (%d keys deleted)", len(keys)))
}

func parsePagination(parts []string) (limit, offset int, cleanParts []string) {
	limit = -1
	offset = 0
	for i := 0; i < len(parts); i++ {
		if parts[i] == "-limit" && i+1 < len(parts) {
			if l, err := strconv.Atoi(parts[i+1]); err == nil {
				limit = l
			}
			i++
		} else if parts[i] == "-offset" && i+1 < len(parts) {
			if o, err := strconv.Atoi(parts[i+1]); err == nil {
				offset = o
			}
			i++
		} else {
			cleanParts = append(cleanParts, parts[i])
		}
	}
	return limit, offset, cleanParts
}

func execScan(parts []string) {
	if !ensureOpen() {
		return
	}

	limit, offset, cleanParts := parsePagination(parts)

	if len(cleanParts) < 2 {
		printError("[ERROR] Syntax Error: Missing arguments.")
		fmt.Printf("%sUsage:%s SCAN <keyN> <keyM> [-limit N] [-offset M] OR SCAN -pre <key> [-limit N] [-offset M]\n", ColorRed, ColorReset)
		return
	}

	if cleanParts[1] == "-pre" {
		if len(cleanParts) < 3 {
			printError("[ERROR] Syntax Error: Missing key argument.")
			fmt.Printf("%sUsage:%s SCAN -pre <key> [-limit N] [-offset M]\n", ColorRed, ColorReset)
			return
		}
		prefix := cleanParts[2]
		runPrefixScan(prefix, limit, offset)
		return
	}

	// Execute range-based scan.
	if len(cleanParts) < 3 {
		// Smart hint: if the single argument looks like a prefix (ends with ':')
		if strings.HasSuffix(cleanParts[1], ":") {
			printError("[ERROR] Syntax Error: Missing keyM argument.")
			fmt.Printf("%sHint:%s Did you mean: SCAN -pre %s\n", ColorCyan, ColorReset, cleanParts[1])
		} else {
			printError("[ERROR] Syntax Error: Missing keyM argument.")
			fmt.Printf("%sUsage:%s SCAN <keyN> <keyM>\n", ColorRed, ColorReset)
		}
		return
	}

	start := cleanParts[1]
	end := cleanParts[2]

	// Ensure start key is not greater than end key.
	if start > end {
		printError("[ERROR] Syntax Error: Invalid key range (keyN > keyM).")
		fmt.Printf("%sUsage:%s SCAN <keyN> <keyM>\n", ColorRed, ColorReset)
		return
	}

	runRangeScan(start, end, limit, offset)
}

func interactivePause() bool {
	fmt.Printf("%s-- Press ENTER for more, or type 'q' to quit --%s", ColorYellow, ColorReset)
	scanner := bufio.NewScanner(os.Stdin)
	if scanner.Scan() {
		text := strings.TrimSpace(scanner.Text())
		if strings.ToLower(text) == "q" {
			return false
		}
	}
	return true
}

func runPrefixScan(prefix string, limit, offset int) {
	it, err := db.NewPrefixIterator([]byte(prefix), nil)
	if err != nil {
		printError(fmt.Sprintf("[ERROR] Scan failed: %v", err))
		return
	}
	defer it.Close()

	count := 0
	skipped := 0
	pageCount := 0
	for it.SeekToFirst(); it.Valid(); it.Next() {
		if skipped < offset {
			skipped++
			continue
		}
		if limit >= 0 && count >= limit {
			break
		}
		fmt.Printf("%s %s\n", string(it.Key()), string(it.Value()))
		count++
		pageCount++
		
		if pageCount >= 20 {
			if !interactivePause() {
				break
			}
			pageCount = 0
		}
	}
	fmt.Printf("(%d results)\n", count)
}

func runRangeScan(start, end string, limit, offset int) {
	it, err := db.NewRangeIterator([]byte(start), []byte(end), nil)
	if err != nil {
		printError(fmt.Sprintf("[ERROR] Scan failed: %v", err))
		return
	}
	defer it.Close()

	count := 0
	skipped := 0
	pageCount := 0
	for it.SeekToFirst(); it.Valid(); it.Next() {
		if skipped < offset {
			skipped++
			continue
		}
		if limit >= 0 && count >= limit {
			break
		}
		fmt.Printf("%s %s\n", string(it.Key()), string(it.Value()))
		count++
		pageCount++
		
		if pageCount >= 20 {
			if !interactivePause() {
				break
			}
			pageCount = 0
		}
	}
	fmt.Printf("(%d results)\n", count)
}

func execClear() {
	// Clear the terminal screen completely including scrollback buffer.
	fmt.Print("\033[2J\033[3J\033[H")
}

type commandHelpInfo struct {
	Command     string
	Syntax      string
	Description string
	Example     string
}

var commandHelpMap = map[string]commandHelpInfo{
	"OPEN": {
		Command:     "OPEN",
		Syntax:      "OPEN <path>",
		Description: "Opens or creates a database at <path> (closing any currently open database first).",
		Example:     "OPEN ./database",
	},
	"CLOSE": {
		Command:     "CLOSE",
		Syntax:      "CLOSE",
		Description: "Safely closes the active database session and returns to offline mode.",
		Example:     "CLOSE",
	},
	"PUT": {
		Command:     "PUT",
		Syntax:      "PUT <key> <value>",
		Description: "Inserts or updates a key-value pair.",
		Example:     "PUT user:1001 Alice",
	},
	"PUTEX": {
		Command:     "PUTEX",
		Syntax:      "PUTEX <key> <value> <ttl_seconds>",
		Description: "Inserts a key-value pair with automatic expiration (TTL) in seconds.",
		Example:     "PUTEX session:999 active_token 300",
	},
	"GET": {
		Command:     "GET",
		Syntax:      "GET <key1> [key2 ...]",
		Description: "Retrieves the value(s) for one or more keys.",
		Example:     "GET user:1001 user:1002",
	},
	"DELETE": {
		Command:     "DELETE",
		Syntax:      "DELETE DB <db_name>  |  DELETE <key1> [key2 ...]",
		Description: "Deletes a database directory (prompting for password if secured) or deletes one or more keys.",
		Example:     "DELETE user:1001 user:1002",
	},
	"SCAN": {
		Command:     "SCAN",
		Syntax:      "SCAN <keyN> <keyM> [-limit N] [-offset M]  |  SCAN -pre <prefix> [-limit N] [-offset M]",
		Description: "Performs lexicographical range scan or prefix scan.",
		Example:     "SCAN -pre user: -limit 20",
	},
	"COUNT": {
		Command:     "COUNT",
		Syntax:      "COUNT  |  COUNT -pre <prefix>",
		Description: "Counts total active key-value pairs in the database or matching a prefix.",
		Example:     "COUNT -pre user:",
	},
	"BATCH": {
		Command:     "BATCH",
		Syntax:      "BATCH",
		Description: "Starts an atomic write batch transaction. PUT/PUTEX/DELETE queue until END.",
		Example:     "BATCH",
	},
	"END": {
		Command:     "END",
		Syntax:      "END",
		Description: "Commits all queued operations in the active write batch atomically to disk.",
		Example:     "END",
	},
	"STATS": {
		Command:     "STATS",
		Syntax:      "STATS  |  STATS --<section>  |  STATS --debug",
		Description: "Displays database operational health dashboard.",
		Example:     "STATS --wal",
	},
	"COMPACT": {
		Command:     "COMPACT",
		Syntax:      "COMPACT",
		Description: "Triggers background LSM-tree compaction to merge SSTables and reclaim space.",
		Example:     "COMPACT",
	},
	"DUMP": {
		Command:     "DUMP",
		Syntax:      "DUMP <filepath>",
		Description: "Exports all active key-value entries to a JSON backup file.",
		Example:     "DUMP ./backup.json",
	},
	"RESTORE": {
		Command:     "RESTORE",
		Syntax:      "RESTORE <filepath>",
		Description: "Imports dataset records from a JSON file atomically using a write batch.",
		Example:     "RESTORE ./backup.json",
	},
	"VIEW": {
		Command:     "VIEW",
		Syntax:      "VIEW .config",
		Description: "Displays contents of <db>/kv_vault/.config with line numbers.",
		Example:     "VIEW .config",
	},
	"EDIT": {
		Command:     "EDIT",
		Syntax:      "EDIT .config",
		Description: "Enters interactive .config editing mode.",
		Example:     "EDIT .config",
	},
	"SAVE": {
		Command:     "SAVE",
		Syntax:      "SAVE .config",
		Description: "Validates .config buffer, writes to kv_vault/.config, and reloads live settings.",
		Example:     "SAVE .config",
	},
	"CANCEL": {
		Command:     "CANCEL",
		Syntax:      "CANCEL .config",
		Description: "Discards unsaved edits and exits .config edit mode.",
		Example:     "CANCEL .config",
	},
	".CONFIG": {
		Command:     ".CONFIG",
		Syntax:      "VIEW .config | EDIT .config | SAVE .config | CANCEL .config",
		Description: "Sections: [WAL] (Sync Mode=per-write fsync|buffered, WAL Directory), [MEMTABLE] (Size Limit), [STORAGE] (Block Size, Compression=None|Zlib|Snappy|Zstd), [COMPACTION] (L0 Trigger, L1 Max Bytes), [LIMITS] (Max Key Size, Max Value Size).",
		Example:     "EDIT .config",
	},
	"CLEAR": {
		Command:     "CLEAR",
		Syntax:      "CLEAR",
		Description: "Clears terminal screen and scrollback buffer.",
		Example:     "CLEAR",
	},
	"HELP": {
		Command:     "HELP",
		Syntax:      "HELP  |  HELP <command_name>",
		Description: "Displays general help menu or detailed documentation for a specific command.",
		Example:     "HELP PUT",
	},
	"EXIT": {
		Command:     "EXIT",
		Syntax:      "EXIT",
		Description: "Gracefully closes the database and exits the CLI.",
		Example:     "EXIT",
	},
	"SET": {
		Command:     "SET",
		Syntax:      "SET user: <username>  |  SET passwd: <password>",
		Description: "Configures encrypted per-database credentials in kv_vault/.credentials.",
		Example:     "SET user: admin",
	},
	"SHOW": {
		Command:     "SHOW",
		Syntax:      "SHOW DB",
		Description: "Lists available databases in the current working directory.",
		Example:     "SHOW DB",
	},
}

func execHelp(parts []string) {
	if len(parts) > 1 {
		target := strings.ToUpper(strings.TrimPrefix(parts[1], "--"))
		if info, ok := commandHelpMap[target]; ok {
			fmt.Println()
			fmt.Printf("%s================ HELP: %s ================%s\n", ColorCyan, info.Command, ColorReset)
			fmt.Printf("  %-12s: %s\n", "Command", info.Command)
			fmt.Printf("  %-12s: %s\n", "Syntax", info.Syntax)
			fmt.Printf("  %-12s: %s\n", "Description", info.Description)
			fmt.Printf("  %-12s: %s\n", "Example", info.Example)
			fmt.Printf("%s===========================================%s\n", ColorCyan, ColorReset)
			fmt.Println()
			return
		}
		printError(fmt.Sprintf("[ERROR] Unknown command '%s' for HELP.", parts[1]))
		fmt.Println("Type HELP to see available commands.")
		return
	}

	fmt.Println("Available Commands:")
	fmt.Println()
	fmt.Printf("  %s── Data & Query ──%s\n", ColorCyan, ColorReset)
	fmt.Println("  PUT <key> <value>          - Insert or update a key-value pair")
	fmt.Println("  PUTEX <key> <val> <ttl>    - Insert with TTL (seconds)")
	fmt.Println("  GET <k1> [k2 ...]          - Retrieve one or more keys")
	fmt.Println("  DELETE <k1> [k2 ...]       - Delete one or more keys")
	fmt.Println("  SCAN <keyN> <keyM>         - Range scan (supports -limit N -offset M)")
	fmt.Println("  SCAN -pre <prefix>         - Prefix scan (supports -limit N -offset M)")
	fmt.Println("  COUNT [-pre <prefix>]      - Count all keys or keys with prefix")
	fmt.Println("  BATCH / END                - Start and commit an atomic write batch")
	fmt.Println()
	fmt.Printf("  %s── Session & Config ──%s\n", ColorCyan, ColorReset)
	fmt.Println("  OPEN <path>                - Open or switch to a database")
	fmt.Println("  CLOSE                      - Close the active database")
	fmt.Println("  SHOW DB                    - List databases in current directory")
	fmt.Println("  DELETE DB <path>           - Delete a database directory")
	fmt.Println("  SET user: <name>           - Set database username")
	fmt.Println("  SET passwd: <pass>         - Set database password")
	fmt.Println("  VIEW/EDIT/SAVE/CANCEL .config - Manage database .config (HELP .config)")
	fmt.Println()
	fmt.Printf("  %s── Admin ──%s\n", ColorCyan, ColorReset)
	fmt.Println("  STATS [--section|--debug]  - Display operational health dashboard")
	fmt.Println("  COMPACT                    - Trigger background compaction")
	fmt.Println("  DUMP / RESTORE <filepath>  - Export or import JSON backup")
	fmt.Println("  CLEAR / HELP / EXIT        - Terminal clear, help, and exit")
	fmt.Println()
	fmt.Printf("%sTip: Type HELP <command_name> for details (e.g. HELP PUT, HELP .config).%s\n", ColorYellow, ColorReset)
}

func execConfigView() {
	var content string
	if isEditingConfig {
		content = strings.Join(configBuffer, "\n")
	} else if isOpen && openPath != "" {
		configPath := engine.GetConfigFilePath(openPath)
		data, err := os.ReadFile(configPath)
		if err != nil {
			content = engine.DefaultConfigFileContent()
		} else {
			content = string(data)
		}
	} else {
		content = engine.DefaultConfigFileContent()
	}

	fmt.Println()
	fmt.Printf("%s================ .config FILE ===============%s\n", ColorCyan, ColorReset)
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			fmt.Printf(" %s[%2d]%s %s%s%s\n", ColorYellow, i+1, ColorReset, ColorCyan, line, ColorReset)
		} else if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			fmt.Printf(" %s[%2d]%s %s%s%s\n", ColorYellow, i+1, ColorReset, "\033[90m", line, ColorReset)
		} else if strings.Contains(line, "=") {
			parts := strings.SplitN(line, "=", 2)
			fmt.Printf(" %s[%2d]%s  %-20s = %s%s%s\n", ColorYellow, i+1, ColorReset, parts[0], ColorGreen, parts[1], ColorReset)
		} else {
			fmt.Printf(" %s[%2d]%s %s\n", ColorYellow, i+1, ColorReset, line)
		}
	}
	fmt.Printf("%s=============================================%s\n", ColorCyan, ColorReset)
	fmt.Println()
}

func execConfigEdit() {
	if !ensureOpen() {
		return
	}
	if isEditingConfig {
		printInfo("[INFO] Already in .config edit mode.")
		return
	}

	// Password gate — if credentials are set, require password to edit config
	if isOpen && openPath != "" {
		vaultDir := engine.GetVaultPath(openPath)
		if engine.HasCredentials(vaultDir) {
			creds, err := engine.LoadCredentials(vaultDir)
			if err != nil {
				printError(fmt.Sprintf("[ERROR] Failed to load credentials: %v", err))
				return
			}
			if creds != nil && creds.PasswordHash != "" {
				pw := promptPassword("Provide password: ")
				if !engine.VerifyPassword(pw, creds.PasswordHash) {
					printError("Access Denied")
					return
				}
			}
		}
	}

	var content string
	if isOpen && openPath != "" {
		configPath := engine.GetConfigFilePath(openPath)
		data, err := os.ReadFile(configPath)
		if err != nil {
			content = engine.DefaultConfigFileContent()
		} else {
			content = string(data)
		}
	} else {
		content = engine.DefaultConfigFileContent()
	}

	configBuffer = strings.Split(content, "\n")
	isEditingConfig = true

	printSuccess("=== ENTERED .config EDIT MODE ===")
	fmt.Println("Editing Buffer Commands:")
	fmt.Println("  SET <line_num> <content>  : Replace a line (e.g. SET 5 Sync Mode = buffered)")
	fmt.Println("  ADD <content>             : Append new line (e.g. ADD [WAL])")
	fmt.Println("  DEL <line_num>             : Delete a line")
	fmt.Println("  VIEW .config               : Preview buffer with line numbers")
	fmt.Println("  SAVE .config               : Validate syntax and save to disk")
	fmt.Println("  CANCEL .config             : Discard un-saved edits and exit edit mode")
	fmt.Println()
	execConfigView()
}

func execConfigSave() {
	if !isEditingConfig {
		printError("[ERROR] Not in .config edit mode. Type EDIT .config to begin.")
		return
	}

	content := strings.Join(configBuffer, "\n")
	newCfg, err := engine.ParseConfigFile(content)
	if err != nil {
		printError("[ERROR] Syntax Validation Failed:")
		fmt.Printf("%s  %v%s\n", ColorRed, err, ColorReset)
		fmt.Println("Changes NOT saved. Please correct the error and run SAVE .config again.")
		return
	}

	if isOpen && openPath != "" {
		configPath := engine.GetConfigFilePath(openPath)
		if err := os.WriteFile(configPath, []byte(content), 0600); err != nil {
			printError(fmt.Sprintf("[ERROR] Failed to save file: %v", err))
			return
		}

		// Re-apply live settings to active DB engine where applicable
		db.ApplyConfig(newCfg)

		printSuccess(fmt.Sprintf("OK (.config saved to %s & settings reloaded)", configPath))
	} else {
		printSuccess("OK (.config validated successfully)")
	}

	isEditingConfig = false
	configBuffer = nil
}

func execConfigCancel() {
	if !isEditingConfig {
		printError("[ERROR] Not in .config edit mode.")
		return
	}
	isEditingConfig = false
	configBuffer = nil
	printInfo("[INFO] .config editing cancelled. Un-saved changes discarded.")
}

func handleConfigEditLine(line string) {
	parts := strings.Fields(line)
	if len(parts) == 0 {
		return
	}

	subCmd := strings.ToUpper(parts[0])

	switch subCmd {
	case "SET":
		if len(parts) < 3 {
			printError("[ERROR] Usage: SET <line_num> <content>")
			return
		}
		lineNum, err := strconv.Atoi(parts[1])
		if err != nil || lineNum < 1 || lineNum > len(configBuffer) {
			printError(fmt.Sprintf("[ERROR] Invalid line number: %s (Valid range: 1..%d)", parts[1], len(configBuffer)))
			return
		}
		newVal := strings.TrimSpace(line[strings.Index(line, parts[1])+len(parts[1]):])
		configBuffer[lineNum-1] = newVal
		printSuccess(fmt.Sprintf("Line %d updated -> '%s'", lineNum, newVal))

	case "ADD":
		if len(parts) < 2 {
			printError("[ERROR] Usage: ADD <content>")
			return
		}
		newVal := strings.TrimSpace(line[len(parts[0]):])
		configBuffer = append(configBuffer, newVal)
		printSuccess(fmt.Sprintf("Line %d added -> '%s'", len(configBuffer), newVal))

	case "DEL":
		if len(parts) < 2 {
			printError("[ERROR] Usage: DEL <line_num>")
			return
		}
		lineNum, err := strconv.Atoi(parts[1])
		if err != nil || lineNum < 1 || lineNum > len(configBuffer) {
			printError(fmt.Sprintf("[ERROR] Invalid line number: %s (Valid range: 1..%d)", parts[1], len(configBuffer)))
			return
		}
		configBuffer = append(configBuffer[:lineNum-1], configBuffer[lineNum:]...)
		printSuccess(fmt.Sprintf("Line %d deleted.", lineNum))

	default:
		// If user types a direct line like `[WAL]` or `Sync Mode = per-write fsync`, auto-append or set!
		if strings.HasPrefix(line, "[") || strings.Contains(line, "=") {
			configBuffer = append(configBuffer, line)
			printSuccess(fmt.Sprintf("Line %d added -> '%s'", len(configBuffer), line))
		} else {
			printError(fmt.Sprintf("[ERROR] Unknown edit subcommand '%s'. Allowed: SET, ADD, DEL, VIEW .config, SAVE .config, CANCEL .config", subCmd))
		}
	}
}

func execConfigHelp(parts []string) {
	if len(parts) > 1 {
		sub := strings.ToUpper(parts[1])
		switch sub {
		case "SET":
			fmt.Println()
			fmt.Printf("%s================ HELP: SET ================%s\n", ColorCyan, ColorReset)
			fmt.Println("  Command     : SET")
			fmt.Println("  Syntax      : SET <line_num> <content>")
			fmt.Println("  Description : Replaces the content of line <line_num> in the .config edit buffer.")
			fmt.Println("  Example     : SET 5 Sync Mode = buffered")
			fmt.Printf("%s===========================================%s\n", ColorCyan, ColorReset)
			fmt.Println()
			return
		case "ADD":
			fmt.Println()
			fmt.Printf("%s================ HELP: ADD ================%s\n", ColorCyan, ColorReset)
			fmt.Println("  Command     : ADD")
			fmt.Println("  Syntax      : ADD <content>")
			fmt.Println("  Description : Appends a new line or section header to the end of the .config edit buffer.")
			fmt.Println("  Example     : ADD [STORAGE]")
			fmt.Printf("%s===========================================%s\n", ColorCyan, ColorReset)
			fmt.Println()
			return
		case "DEL":
			fmt.Println()
			fmt.Printf("%s================ HELP: DEL ================%s\n", ColorCyan, ColorReset)
			fmt.Println("  Command     : DEL")
			fmt.Println("  Syntax      : DEL <line_num>")
			fmt.Println("  Description : Removes the line at position <line_num> from the .config edit buffer.")
			fmt.Println("  Example     : DEL 7")
			fmt.Printf("%s===========================================%s\n", ColorCyan, ColorReset)
			fmt.Println()
			return
		case "VIEW", "VIEW.CONFIG", ".CONFIG":
			fmt.Println()
			fmt.Printf("%s================ HELP: VIEW .config ================%s\n", ColorCyan, ColorReset)
			fmt.Println("  Command     : VIEW .config")
			fmt.Println("  Syntax      : VIEW .config")
			fmt.Println("  Description : Previews the current edit buffer with line numbers and syntax highlighting.")
			fmt.Println("  Example     : VIEW .config")
			fmt.Printf("%s====================================================%s\n", ColorCyan, ColorReset)
			fmt.Println()
			return
		case "SAVE", "SAVE.CONFIG":
			fmt.Println()
			fmt.Printf("%s================ HELP: SAVE .config ================%s\n", ColorCyan, ColorReset)
			fmt.Println("  Command     : SAVE .config")
			fmt.Println("  Syntax      : SAVE .config")
			fmt.Println("  Description : Validates buffer syntax & data types. If valid, saves to kv_vault/.config and reloads live settings.")
			fmt.Println("  Example     : SAVE .config")
			fmt.Printf("%s====================================================%s\n", ColorCyan, ColorReset)
			fmt.Println()
			return
		case "CANCEL", "CANCEL.CONFIG":
			fmt.Println()
			fmt.Printf("%s================ HELP: CANCEL .config ================%s\n", ColorCyan, ColorReset)
			fmt.Println("  Command     : CANCEL .config")
			fmt.Println("  Syntax      : CANCEL .config")
			fmt.Println("  Description : Discards un-saved buffer edits and exits .config edit mode.")
			fmt.Println("  Example     : CANCEL .config")
			fmt.Printf("%s======================================================%s\n", ColorCyan, ColorReset)
			fmt.Println()
			return
		}
	}

	fmt.Println()
	fmt.Printf("%s================ .config EDIT HELP ================%s\n", ColorCyan, ColorReset)
	fmt.Println("Subcommands for managing the active .config edit buffer:")
	fmt.Println()
	fmt.Println("  SET <line_num> <content>  - Replace content at line <line_num> (e.g. SET 5 Sync Mode = buffered)")
	fmt.Println("  ADD <content>             - Append a new line or section (e.g. ADD [STORAGE])")
	fmt.Println("  DEL <line_num>            - Delete line at position <line_num> (e.g. DEL 7)")
	fmt.Println("  VIEW .config              - Preview buffer with line numbers & syntax colors")
	fmt.Println("  SAVE .config              - Validate syntax & save to kv_vault/.config")
	fmt.Println("  CANCEL .config            - Discard un-saved edits and exit edit mode")
	fmt.Println("  HELP [subcommand]         - Display this help menu or detailed subcommand help")
	fmt.Printf("%s===================================================%s\n", ColorCyan, ColorReset)
	fmt.Println()
}

func execBatch() {
	if !ensureOpen() {
		return
	}
	if inBatch {
		printError("[ERROR] Already in a batch.")
		return
	}
	inBatch = true
	currentBatch = engine.NewWriteBatch()
	printSuccess("Batch started. Type END to commit.")
}

func execEnd() {
	if !ensureOpen() {
		return
	}
	if !inBatch {
		printError("[ERROR] Not in a batch.")
		return
	}
	
	err := db.CommitBatch(currentBatch)
	if err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: Batch commit failed (%v)", err))
	} else {
		printSuccess(fmt.Sprintf("OK (%d operations committed)", currentBatch.Count()))
	}
	
	inBatch = false
	currentBatch = nil
}

func execStats(parts []string) {
	if !ensureOpen() {
		return
	}
	stats := db.Stats()

	// ── Helpers ──

	formatBytes := func(b int64) string {
		const (
			KB = 1024
			MB = 1024 * KB
			GB = 1024 * MB
		)
		switch {
		case b >= GB:
			return fmt.Sprintf("%.1f GB", float64(b)/float64(GB))
		case b >= MB:
			return fmt.Sprintf("%.1f MB", float64(b)/float64(MB))
		case b >= KB:
			return fmt.Sprintf("%.1f KB", float64(b)/float64(KB))
		default:
			return fmt.Sprintf("%d B", b)
		}
	}

	formatUptime := func(d time.Duration) string {
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		s := int(d.Seconds()) % 60
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}

	hitRate := func(hits, misses uint64) string {
		total := hits + misses
		if total == 0 {
			return "N/A"
		}
		return fmt.Sprintf("%.1f%%", float64(hits)/float64(total)*100)
	}

	healthColor := func(level string) string {
		switch level {
		case "green":
			return ColorGreen
		case "yellow":
			return ColorYellow
		case "red":
			return ColorRed
		default:
			return ColorReset
		}
	}

	header := func(title string) {
		pad := 42 - len(title) - 2
		left := pad / 2
		right := pad - left
		fmt.Printf("%s%s %s %s%s\n", ColorCyan, strings.Repeat("=", left), title, strings.Repeat("=", right), ColorReset)
	}

	row := func(label, value string) {
		fmt.Printf("  %-24s: %s\n", label, value)
	}

	colorRow := func(label, value, color string) {
		fmt.Printf("  %-24s: %s%s%s\n", label, healthColor(color), value, ColorReset)
	}

	compressionName := func(t int) string {
		switch t {
		case sstable.NoCompression:
			return "None"
		case sstable.ZlibCompression:
			return "Zlib"
		case sstable.SnappyCompression:
			return "Snappy"
		case sstable.ZstdCompression:
			return "Zstd"
		default:
			return "Unknown"
		}
	}

	// ── Section Renderers ──

	renderEngine := func() {
		header("ENGINE")
		row("Uptime", formatUptime(time.Since(startTime)))
		row("Version", "v1.0.0.post1")
		colorRow("State", "RUNNING", "green")
		if stats.RecoveredFromWAL {
			colorRow("Recovery", "Replayed WAL on Open", "yellow")
		} else {
			colorRow("Recovery", "Clean Open (No WAL Replay)", "green")
		}
	}

	renderOperations := func() {
		header("OPERATIONS")
		row("PUT Operations", fmt.Sprintf("%d", stats.PutCount))
		row("GET Operations", fmt.Sprintf("%d", stats.GetCount))
		row("DELETE Operations", fmt.Sprintf("%d", stats.DeleteCount))
		row("SCAN Operations", fmt.Sprintf("%d", stats.ScanCount))
		row("BATCH Commits", fmt.Sprintf("%d", stats.BatchCount))
		row("BATCH Operations", fmt.Sprintf("%d", stats.BatchOpCount))
	}

	renderWAL := func() {
		header("WAL")
		row("Active WAL Segment", stats.ActiveWALName)
		// Health color for segment count
		segColor := "green"
		if stats.WALSegmentCount > 10 {
			segColor = "red"
		} else if stats.WALSegmentCount > 4 {
			segColor = "yellow"
		}
		colorRow("Segments", fmt.Sprintf("%d", stats.WALSegmentCount), segColor)
		// Health color for WAL size
		walSizeColor := "green"
		if stats.WALTotalSize > 500*1024*1024 {
			walSizeColor = "red"
		} else if stats.WALTotalSize > 100*1024*1024 {
			walSizeColor = "yellow"
		}
		colorRow("Total WAL Size", formatBytes(stats.WALTotalSize), walSizeColor)
		syncMode := "Disabled"
		if stats.SyncWrites {
			syncMode = "Enabled (per-write fsync)"
		}
		row("Sync Mode", syncMode)
	}

	renderMemory := func() {
		header("MEMORY")
		row("Memtable Entries", fmt.Sprintf("%d", stats.MemtableEntries))
		// Memtable size with percentage and health
		pct := float64(0)
		if stats.FlushThreshold > 0 {
			pct = float64(stats.MemtableSize) / float64(stats.FlushThreshold) * 100
		}
		memColor := "green"
		if pct > 90 {
			memColor = "red"
		} else if pct > 70 {
			memColor = "yellow"
		}
		colorRow("Memtable Size", fmt.Sprintf("%s / %s (%.1f%%)",
			formatBytes(int64(stats.MemtableSize)),
			formatBytes(int64(stats.FlushThreshold)), pct), memColor)
		row("Flush Threshold", formatBytes(int64(stats.FlushThreshold)))
		row("Flushes Completed", fmt.Sprintf("%d", stats.FlushCount))
		// Runtime memory
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		memUsageColor := "green"
		if m.Alloc > 500*1024*1024 {
			memUsageColor = "red"
		} else if m.Alloc > 100*1024*1024 {
			memUsageColor = "yellow"
		}
		colorRow("Memory Usage", formatBytes(int64(m.Alloc)), memUsageColor)
	}

	renderStorage := func() {
		header("STORAGE")
		l0Color := "green"
		if stats.ActiveLevel0 > 8 {
			l0Color = "red"
		} else if stats.ActiveLevel0 > 4 {
			l0Color = "yellow"
		}
		colorRow("Active L0 Files", fmt.Sprintf("%d", stats.ActiveLevel0), l0Color)
		row("Total SSTables", fmt.Sprintf("%d", stats.TotalSSTables))
		diskColor := "green"
		if stats.TotalDiskSize > 10*1024*1024*1024 {
			diskColor = "red"
		} else if stats.TotalDiskSize > 1024*1024*1024 {
			diskColor = "yellow"
		}
		colorRow("Disk Usage", formatBytes(stats.TotalDiskSize), diskColor)
		row("Compression", compressionName(stats.CompressionType))
	}

	renderCache := func() {
		header("CACHE")
		row("Cache Hits", fmt.Sprintf("%d", stats.CacheHits))
		row("Cache Misses", fmt.Sprintf("%d", stats.CacheMisses))
		row("Cache Usage", fmt.Sprintf("%s / %s", formatBytes(int64(stats.CacheUsage)), formatBytes(int64(stats.CacheSize))))
		hr := hitRate(stats.CacheHits, stats.CacheMisses)
		cacheColor := "green"
		if hr != "N/A" {
			total := stats.CacheHits + stats.CacheMisses
			if total > 0 {
				rate := float64(stats.CacheHits) / float64(total) * 100
				if rate < 30 {
					cacheColor = "red"
				} else if rate < 60 {
					cacheColor = "yellow"
				}
			}
		}
		colorRow("Hit Rate", hr, cacheColor)
	}

	renderBloom := func() {
		header("BLOOM FILTER")
		row("Hits", fmt.Sprintf("%d", stats.BloomHits))
		row("Misses", fmt.Sprintf("%d", stats.BloomMisses))
		hr := hitRate(stats.BloomHits, stats.BloomMisses)
		bloomColor := "green"
		if hr != "N/A" {
			total := stats.BloomHits + stats.BloomMisses
			if total > 0 {
				rate := float64(stats.BloomHits) / float64(total) * 100
				if rate < 30 {
					bloomColor = "red"
				} else if rate < 60 {
					bloomColor = "yellow"
				}
			}
		}
		colorRow("Hit Rate", hr, bloomColor)
	}

	renderSSTs := func() {
		header("SSTs")
		for l := 0; l < 7; l++ {
			if stats.LevelFiles[l] > 0 {
				label := "files"
				if stats.LevelFiles[l] == 1 {
					label = "file"
				}
				row(fmt.Sprintf("L%d", l), fmt.Sprintf("%d %s (%s)", stats.LevelFiles[l], label, formatBytes(stats.LevelBytes[l])))
			}
		}
		if stats.TotalSSTables == 0 {
			row("(empty)", "No SSTables on disk")
		}
	}

	renderCompaction := func() {
		header("COMPACTION")
		row("Completed", fmt.Sprintf("%d", stats.CompactCount))
		runColor := "green"
		if stats.ActiveCompactions > 0 {
			runColor = "yellow"
		}
		colorRow("Running", fmt.Sprintf("%d", stats.ActiveCompactions), runColor)
		queueStatus := "Idle"
		if stats.ActiveLevel0 > 4 {
			queueStatus = fmt.Sprintf("L0 Pending (%d files)", stats.ActiveLevel0)
		}
		colorRow("Queue", queueStatus, "green")
	}

	renderDebug := func() {
		header("DEBUG")
		row("Next Sequence", fmt.Sprintf("%d", stats.NextSeq))
		row("Next File Number", fmt.Sprintf("%d", stats.NextFileNum))
		row("Block Size", formatBytes(int64(stats.BlockSize)))
		row("Compression Type", fmt.Sprintf("%d (%s)", stats.CompressionType, compressionName(stats.CompressionType)))
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		row("Go Routines", fmt.Sprintf("%d", runtime.NumGoroutine()))
		row("Heap Alloc", formatBytes(int64(m.HeapAlloc)))
		row("Total Alloc", formatBytes(int64(m.TotalAlloc)))
		row("Sys Memory", formatBytes(int64(m.Sys)))
		row("GC Cycles", fmt.Sprintf("%d", m.NumGC))
	}

	// ── Section dispatch map ──
	sections := map[string]func(){
		"engine":     renderEngine,
		"operations": renderOperations,
		"ops":        renderOperations,
		"wal":        renderWAL,
		"memory":     renderMemory,
		"mem":        renderMemory,
		"storage":    renderStorage,
		"cache":      renderCache,
		"bloom":      renderBloom,
		"ssts":       renderSSTs,
		"compaction":  renderCompaction,
		"compact":     renderCompaction,
		"debug":      renderDebug,
	}

	// ── Dispatch ──
	if len(parts) > 1 {
		arg := strings.ToLower(strings.TrimPrefix(parts[1], "--"))
		if fn, ok := sections[arg]; ok {
			fmt.Println()
			fn()
			fmt.Println()
		} else {
			printError(fmt.Sprintf("[ERROR] Unknown stats section: '%s'", arg))
			fmt.Print("Available: ")
			available := []string{"engine", "operations", "wal", "memory", "storage", "cache", "bloom", "ssts", "compaction", "debug"}
			fmt.Println(strings.Join(available, ", "))
		}
		return
	}

	// ── Full output ──
	fmt.Println()
	renderEngine()
	renderOperations()
	renderWAL()
	renderMemory()
	renderStorage()
	renderCache()
	renderBloom()
	renderSSTs()
	renderCompaction()
	fmt.Println()
}

func execCount(parts []string) {
	if !ensureOpen() {
		return
	}
	
	if len(parts) > 1 && parts[1] == "-pre" {
		if len(parts) < 3 {
			printError("[ERROR] Syntax Error: Missing prefix argument.")
			fmt.Printf("%sUsage:%s COUNT -pre <prefix>\n", ColorRed, ColorReset)
			return
		}
		prefix := parts[2]
		stream, err := db.Prefix([]byte(prefix))
		if err != nil {
			printError(fmt.Sprintf("[ERROR] Count failed: %v", err))
			return
		}
		count := stream.Count()
		fmt.Printf("%d\n", count)
		return
	}
	
	stream, err := db.All()
	if err != nil {
		printError(fmt.Sprintf("[ERROR] Count failed: %v", err))
		return
	}
	count := stream.Count()
	fmt.Printf("%d\n", count)
}

func execCompact() {
	if !ensureOpen() {
		return
	}
	fmt.Println("Triggering background compaction...")
	db.TriggerCompactionAsync()
	printSuccess("OK")
}

func execExit() {
	fmt.Println("Shutting down...")
	if isOpen && db != nil {
		db.Close()
	}
	os.Exit(0)
}

func ensureOpen() bool {
	if !isOpen {
		printError("[ERROR] State Error: Database not opened.")
		fmt.Printf("%sUsage:%s OPEN <path>\n", ColorRed, ColorReset)
		return false
	}
	return true
}

// --- New Commands ---

// execPutEx inserts a key with a TTL (time-to-live) in seconds.
func execPutEx(line string, parts []string) {
	if !ensureOpen() {
		return
	}
	if len(parts) < 4 {
		printError("[ERROR] Syntax Error: Missing arguments.")
		fmt.Printf("%sUsage:%s PUTEX <key> <value> <ttl_seconds>\n", ColorRed, ColorReset)
		return
	}

	key := parts[1]

	// Parse TTL from the last argument.
	ttlStr := parts[len(parts)-1]
	ttlSec, err := strconv.Atoi(ttlStr)
	if err != nil || ttlSec <= 0 {
		printError("[ERROR] Syntax Error: TTL must be a positive integer (seconds).")
		fmt.Printf("%sUsage:%s PUTEX <key> <value> <ttl_seconds>\n", ColorRed, ColorReset)
		return
	}

	// Extract value: everything between key and the last TTL argument.
	rest := strings.TrimSpace(line[len(parts[0]):]) // remove PUTEX
	rest = strings.TrimSpace(rest[len(parts[1]):])   // remove key
	// Remove the trailing TTL from the value string.
	lastSpace := strings.LastIndex(rest, " ")
	if lastSpace < 0 {
		printError("[ERROR] Syntax Error: Missing value argument.")
		fmt.Printf("%sUsage:%s PUTEX <key> <value> <ttl_seconds>\n", ColorRed, ColorReset)
		return
	}
	value := strings.TrimSpace(rest[:lastSpace])
	if value == "" {
		printError("[ERROR] Syntax Error: Missing value argument.")
		fmt.Printf("%sUsage:%s PUTEX <key> <value> <ttl_seconds>\n", ColorRed, ColorReset)
		return
	}

	ttl := time.Duration(ttlSec) * time.Second
	if inBatch {
		currentBatch.PutWithTTL([]byte(key), []byte(value), ttl)
		printSuccess(fmt.Sprintf("QUEUED (expires in %ds)", ttlSec))
		return
	}
	if err := db.PutWithTTL([]byte(key), []byte(value), ttl); err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: Write failed (%v)", err))
		return
	}
	printSuccess(fmt.Sprintf("OK (expires in %ds)", ttlSec))
}

// dumpEntry is the JSON structure for DUMP/RESTORE.
type dumpEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// execDump exports all key-value pairs to a JSON file.
func execDump(parts []string) {
	if !ensureOpen() {
		return
	}
	if len(parts) < 2 {
		printError("[ERROR] Syntax Error: Missing filepath argument.")
		fmt.Printf("%sUsage:%s DUMP <filepath>\n", ColorRed, ColorReset)
		return
	}

	filePath := parts[1]

	it, err := db.NewIterator(nil)
	if err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: Iterator failed (%v)", err))
		return
	}
	defer it.Close()

	var entries []dumpEntry
	for it.SeekToFirst(); it.Valid(); it.Next() {
		entries = append(entries, dumpEntry{
			Key:   string(it.Key()),
			Value: string(it.Value()),
		})
	}

	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: JSON encoding failed (%v)", err))
		return
	}

	if err := os.WriteFile(filePath, data, 0600); err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: File write failed (%v)", err))
		return
	}

	printSuccess(fmt.Sprintf("OK (%d entries exported to %s)", len(entries), filePath))
}

// execRestore imports key-value pairs from a JSON file using a write batch.
func execRestore(parts []string) {
	if !ensureOpen() {
		return
	}
	if len(parts) < 2 {
		printError("[ERROR] Syntax Error: Missing filepath argument.")
		fmt.Printf("%sUsage:%s RESTORE <filepath>\n", ColorRed, ColorReset)
		return
	}

	filePath := parts[1]

	data, err := os.ReadFile(filePath)
	if err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: File read failed (%v)", err))
		return
	}

	var entries []dumpEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: JSON decode failed (%v)", err))
		return
	}

	batch := engine.NewWriteBatch()
	for _, e := range entries {
		batch.Put([]byte(e.Key), []byte(e.Value))
	}

	if err := db.CommitBatch(batch); err != nil {
		printError(fmt.Sprintf("[ERROR] System Error: Batch commit failed (%v)", err))
		return
	}

	printSuccess(fmt.Sprintf("OK (%d entries restored from %s)", len(entries), filePath))
}
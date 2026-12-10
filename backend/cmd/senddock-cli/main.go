package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	_ "github.com/lib/pq"
	"github.com/senddock/senddock/internal/service"
)

const (
	exitOK     = 0
	exitUsage  = 1
	exitSystem = 2
)

type cliEnv struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	getenv func(string) string
}

func main() {
	env := &cliEnv{
		stdin:  os.Stdin,
		stdout: os.Stdout,
		stderr: os.Stderr,
		getenv: os.Getenv,
	}
	os.Exit(env.run(os.Args[1:]))
}

func (e *cliEnv) run(args []string) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		e.printRootHelp()
		return exitOK
	}

	switch args[0] {
	case "admin":
		return e.runAdmin(args[1:])
	case "secrets":
		return e.runSecrets(args[1:])
	case "license":
		return e.runLicense(args[1:])
	case "migrate":
		return e.runMigrate(args[1:])
	case "health":
		return e.runHealth(args[1:])
	case "version":
		return e.runVersion(args[1:])
	default:
		fmt.Fprintf(e.stderr, "unknown command %q\n\n", args[0])
		e.printRootHelp()
		return exitUsage
	}
}

func isHelpArg(s string) bool {
	return s == "-h" || s == "--help" || s == "help"
}

func (e *cliEnv) printRootHelp() {
	fmt.Fprint(e.stdout, `senddock-cli — server-side admin and operations CLI for SendDock

Usage:
  senddock-cli <command> [subcommand] [flags]

Commands:
  admin     Manage admin accounts (create, reset-password, list)
  secrets   Rotate encrypted credentials at rest (rotate)
  license   Manage the stored Pro/Team license key (activate, status)
  migrate   Run database migrations via goose (up, down, status)
  health    Check PostgreSQL and Redis connectivity
  version   Print the CLI version

Environment:
  DATABASE_URL             PostgreSQL connection string (required for DB commands)
  MIGRATIONS_DATABASE_URL  Optional DDL connection string used by migrate
  REDIS_URL                Optional Redis connection string checked by health
  ENCRYPTION_KEYS          Comma-separated encryption keys (newest first)
  ENCRYPTION_KEY           Single encryption key (falls back to JWT_SECRET)
  JWT_SECRET               Fallback encryption key when ENCRYPTION_KEY is unset

Exit codes:
  0  Success
  1  Invalid arguments or user error
  2  System or database error

Run "senddock-cli <command> --help" for command-specific flags.
`)
}

func (e *cliEnv) openDB() (*sql.DB, error) {
	dsn := strings.TrimSpace(e.getenv("DATABASE_URL"))
	if dsn == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	conn, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.PingContext(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func (e *cliEnv) buildKeyring() (*service.Keyring, bool, error) {
	keys, fallback := service.ParseEncryptionKeys(
		e.getenv("ENCRYPTION_KEYS"),
		e.getenv("ENCRYPTION_KEY"),
		e.getenv("JWT_SECRET"),
	)
	if len(keys) == 0 {
		return nil, fallback, errors.New("set ENCRYPTION_KEYS, ENCRYPTION_KEY, or JWT_SECRET")
	}
	kr, err := service.NewKeyring(keys)
	if err != nil {
		return nil, fallback, err
	}
	return kr, fallback, nil
}

func (e *cliEnv) readLine(prompt string) (string, error) {
	if prompt != "" {
		fmt.Fprint(e.stderr, prompt)
	}
	reader := bufio.NewReader(e.stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func (e *cliEnv) confirm(prompt string) (bool, error) {
	ans, err := e.readLine(prompt + " [y/N]: ")
	if err != nil {
		return false, err
	}
	ans = strings.ToLower(strings.TrimSpace(ans))
	return ans == "y" || ans == "yes", nil
}

func (e *cliEnv) writeJSON(v any) int {
	enc := json.NewEncoder(e.stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(e.stderr, "error encoding json: %v\n", err)
		return exitSystem
	}
	return exitOK
}

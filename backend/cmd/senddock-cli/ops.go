package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/settings"
	"github.com/senddock/senddock/internal/version"
)

func (e *cliEnv) runSecrets(args []string) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		e.printSecretsHelp()
		return exitOK
	}
	switch args[0] {
	case "rotate":
		return e.runSecretsRotate(args[1:])
	default:
		fmt.Fprintf(e.stderr, "unknown secrets subcommand %q\n\n", args[0])
		e.printSecretsHelp()
		return exitUsage
	}
}

func (e *cliEnv) printSecretsHelp() {
	fmt.Fprint(e.stdout, `Usage:
  senddock-cli secrets <subcommand> [flags]

Subcommands:
  rotate  Re-encrypt stored SMTP, IMAP, and license credentials with the newest key in ENCRYPTION_KEYS

Examples:
  senddock-cli secrets rotate --dry-run
  senddock-cli secrets rotate --json
`)
}

type rotateSummary struct {
	PrimaryKeyID   string `json:"primary_key_id"`
	DryRun         bool   `json:"dry_run"`
	Checked        int    `json:"checked"`
	Rotated        int    `json:"rotated"`
	AlreadyCurrent int    `json:"already_current"`
	Failed         int    `json:"failed"`
}

func (e *cliEnv) runSecretsRotate(args []string) int {
	fs := flag.NewFlagSet("secrets rotate", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	dryRun := fs.Bool("dry-run", false, "report rows needing rotation without writing")
	asJSON := fs.Bool("json", false, "output as JSON")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "Usage: senddock-cli secrets rotate [--dry-run] [--json]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	kr, fallback, err := e.buildKeyring()
	if err != nil {
		fmt.Fprintf(e.stderr, "error configuring encryption keys: %v\n", err)
		return exitUsage
	}
	if fallback {
		fmt.Fprintln(e.stderr, "warning: ENCRYPTION_KEYS/ENCRYPTION_KEY unset; using JWT_SECRET fallback")
	}

	conn, err := e.openDB()
	if err != nil {
		fmt.Fprintf(e.stderr, "error connecting to database: %v\n", err)
		return exitSystem
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	summary := rotateSummary{
		PrimaryKeyID: kr.PrimaryID(),
		DryRun:       *dryRun,
	}

	type targetSpec struct {
		label       string
		selectQuery string
		updateQuery string
	}
	targets := []targetSpec{
		{
			label:       "instance_settings.license_key_encrypted",
			selectQuery: `SELECT id::text, license_key_encrypted FROM instance_settings WHERE license_key_encrypted <> ''`,
			updateQuery: `UPDATE instance_settings SET license_key_encrypted = $1, updated_at = NOW() WHERE id = $2::boolean`,
		},
		{
			label:       "projects.smtp_password_encrypted",
			selectQuery: `SELECT id::text, smtp_password_encrypted FROM projects WHERE smtp_password_encrypted IS NOT NULL AND smtp_password_encrypted <> ''`,
			updateQuery: `UPDATE projects SET smtp_password_encrypted = $1 WHERE id = $2::uuid`,
		},
		{
			label:       "projects.bounce_imap_password_encrypted",
			selectQuery: `SELECT id::text, bounce_imap_password_encrypted FROM projects WHERE bounce_imap_password_encrypted IS NOT NULL AND bounce_imap_password_encrypted <> ''`,
			updateQuery: `UPDATE projects SET bounce_imap_password_encrypted = $1 WHERE id = $2::uuid`,
		},
	}

	for _, t := range targets {
		rows, err := conn.QueryContext(ctx, t.selectQuery)
		if err != nil {
			fmt.Fprintf(e.stderr, "error querying %s: %v\n", t.label, err)
			return exitSystem
		}
		type item struct {
			id  string
			val string
		}
		var items []item
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.id, &it.val); err != nil {
				rows.Close()
				fmt.Fprintf(e.stderr, "error scanning %s: %v\n", t.label, err)
				return exitSystem
			}
			items = append(items, it)
		}
		if err := rows.Close(); err != nil {
			fmt.Fprintf(e.stderr, "error closing rows for %s: %v\n", t.label, err)
			return exitSystem
		}

		for _, it := range items {
			summary.Checked++
			pt, needsRe, err := kr.DecryptWithStatus(it.val)
			if err != nil {
				summary.Failed++
				fmt.Fprintf(e.stderr, "failed to decrypt %s (id=%s): %v\n", t.label, it.id, err)
				continue
			}
			if !needsRe {
				summary.AlreadyCurrent++
				continue
			}
			if !*dryRun {
				sealed, encErr := kr.Encrypt(pt)
				if encErr != nil {
					summary.Failed++
					fmt.Fprintf(e.stderr, "failed to re-encrypt %s (id=%s): %v\n", t.label, it.id, encErr)
					continue
				}
				if _, updErr := conn.ExecContext(ctx, t.updateQuery, sealed, it.id); updErr != nil {
					summary.Failed++
					fmt.Fprintf(e.stderr, "failed to update %s (id=%s): %v\n", t.label, it.id, updErr)
					continue
				}
			}
			summary.Rotated++
		}
	}

	if *asJSON {
		code := e.writeJSON(summary)
		if summary.Failed > 0 {
			return exitSystem
		}
		return code
	}

	mode := "Rotated"
	if *dryRun {
		mode = "Would rotate"
	}
	fmt.Fprintf(e.stdout, "Primary key: %s\nChecked: %d | %s: %d | Already current: %d | Failed: %d\n",
		summary.PrimaryKeyID, summary.Checked, mode, summary.Rotated, summary.AlreadyCurrent, summary.Failed)
	if summary.Failed > 0 {
		return exitSystem
	}
	return exitOK
}

func (e *cliEnv) runLicense(args []string) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		e.printLicenseHelp()
		return exitOK
	}
	switch args[0] {
	case "activate":
		return e.runLicenseActivate(args[1:])
	case "status":
		return e.runLicenseStatus(args[1:])
	default:
		fmt.Fprintf(e.stderr, "unknown license subcommand %q\n\n", args[0])
		e.printLicenseHelp()
		return exitUsage
	}
}

func (e *cliEnv) printLicenseHelp() {
	fmt.Fprint(e.stdout, `Usage:
  senddock-cli license <subcommand> [flags]

Subcommands:
  activate  Store an encrypted Pro/Team license key in instance_settings
  status    Show whether a license key is stored and readable

Examples:
  senddock-cli license activate --key <license-key>
  senddock-cli license status --json
`)
}

func (e *cliEnv) runLicenseActivate(args []string) int {
	fs := flag.NewFlagSet("license activate", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	key := fs.String("key", "", "license key (reads from stdin if omitted)")
	asJSON := fs.Bool("json", false, "output as JSON")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "Usage: senddock-cli license activate [--key <license-key>] [--json]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	rawKey := strings.TrimSpace(*key)
	if rawKey == "" {
		var err error
		rawKey, err = e.readLine("License key: ")
		if err != nil {
			fmt.Fprintf(e.stderr, "error reading key: %v\n", err)
			return exitSystem
		}
		rawKey = strings.TrimSpace(rawKey)
	}
	if rawKey == "" {
		fmt.Fprintln(e.stderr, "error: --key is required")
		return exitUsage
	}

	kr, _, err := e.buildKeyring()
	if err != nil {
		fmt.Fprintf(e.stderr, "error configuring encryption keys: %v\n", err)
		return exitUsage
	}

	conn, err := e.openDB()
	if err != nil {
		fmt.Fprintf(e.stderr, "error connecting to database: %v\n", err)
		return exitSystem
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	q := db.New(conn)
	if err := q.EnsureInstanceSettingsRow(ctx); err != nil {
		fmt.Fprintf(e.stderr, "error ensuring instance settings row: %v\n", err)
		return exitSystem
	}

	provider := settings.NewProvider(q, kr)
	if err := provider.SetLicenseKey(ctx, rawKey); err != nil {
		fmt.Fprintf(e.stderr, "error storing license key: %v\n", err)
		return exitSystem
	}

	if *asJSON {
		return e.writeJSON(map[string]any{"stored": true, "primary_key_id": kr.PrimaryID()})
	}
	fmt.Fprintln(e.stdout, "License key encrypted and stored in instance_settings.")
	return exitOK
}

func (e *cliEnv) runLicenseStatus(args []string) int {
	fs := flag.NewFlagSet("license status", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	asJSON := fs.Bool("json", false, "output as JSON")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "Usage: senddock-cli license status [--json]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	kr, _, err := e.buildKeyring()
	if err != nil {
		fmt.Fprintf(e.stderr, "error configuring encryption keys: %v\n", err)
		return exitUsage
	}

	conn, err := e.openDB()
	if err != nil {
		fmt.Fprintf(e.stderr, "error connecting to database: %v\n", err)
		return exitSystem
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	q := db.New(conn)
	if err := q.EnsureInstanceSettingsRow(ctx); err != nil {
		fmt.Fprintf(e.stderr, "error ensuring instance settings row: %v\n", err)
		return exitSystem
	}
	row, err := q.GetInstanceSettings(ctx)
	if err != nil {
		fmt.Fprintf(e.stderr, "error reading instance settings: %v\n", err)
		return exitSystem
	}

	hasKey := row.LicenseKeyEncrypted != ""
	readable := false
	needsRotation := false
	if hasKey {
		if _, needsRe, decErr := kr.DecryptWithStatus(row.LicenseKeyEncrypted); decErr == nil {
			readable = true
			needsRotation = needsRe
		}
	}

	if *asJSON {
		return e.writeJSON(map[string]any{
			"has_license":    hasKey,
			"readable":       readable,
			"needs_rotation": needsRotation,
		})
	}

	if !hasKey {
		fmt.Fprintln(e.stdout, "License: none stored (Community tier)")
		return exitOK
	}
	if !readable {
		fmt.Fprintln(e.stdout, "License: stored, but cannot be decrypted with the current encryption keys")
		return exitSystem
	}
	suffix := ""
	if needsRotation {
		suffix = " (encrypted with an older key — run 'senddock-cli secrets rotate')"
	}
	fmt.Fprintf(e.stdout, "License: stored and readable%s\n", suffix)
	return exitOK
}

func (e *cliEnv) runMigrate(args []string) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		e.printMigrateHelp()
		return exitOK
	}

	action := args[0]
	if action == "ensure-role" {
		return e.runMigrateEnsureRole(args[1:])
	}
	if action != "up" && action != "down" && action != "status" {
		fmt.Fprintf(e.stderr, "unknown migrate action %q (use up, down, status, or ensure-role)\n", action)
		return exitUsage
	}

	fs := flag.NewFlagSet("migrate "+action, flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	dir := fs.String("dir", "", "migrations directory (auto-detected if omitted)")
	fs.Usage = func() {
		fmt.Fprintf(e.stderr, "Usage: senddock-cli migrate %s [--dir <path>]\n", action)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	dsn := strings.TrimSpace(e.getenv("MIGRATIONS_DATABASE_URL"))
	if dsn == "" {
		dsn = strings.TrimSpace(e.getenv("DATABASE_URL"))
	}
	if dsn == "" {
		fmt.Fprintln(e.stderr, "error: MIGRATIONS_DATABASE_URL or DATABASE_URL is required")
		return exitUsage
	}

	migDir := strings.TrimSpace(*dir)
	if migDir == "" {
		for _, candidate := range []string{"./migrations", "/app/migrations", "./backend/migrations"} {
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				migDir = candidate
				break
			}
		}
	}
	if migDir == "" {
		fmt.Fprintln(e.stderr, "error: could not find migrations directory; pass --dir")
		return exitUsage
	}

	cmd := exec.Command("goose", "-dir", migDir, "postgres", dsn, action)
	cmd.Stdout = e.stdout
	cmd.Stderr = e.stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(e.stderr, "goose %s failed: %v\n", action, err)
		return exitSystem
	}
	return exitOK
}

func (e *cliEnv) runMigrateEnsureRole(args []string) int {
	fs := flag.NewFlagSet("migrate ensure-role", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "Usage: senddock-cli migrate ensure-role")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	migDSN := strings.TrimSpace(e.getenv("MIGRATIONS_DATABASE_URL"))
	appDSN := strings.TrimSpace(e.getenv("DATABASE_URL"))
	if migDSN == "" || appDSN == "" {
		return exitOK
	}

	migURL, err := url.Parse(migDSN)
	if err != nil {
		fmt.Fprintf(e.stderr, "error parsing MIGRATIONS_DATABASE_URL: %v\n", err)
		return exitSystem
	}
	appURL, err := url.Parse(appDSN)
	if err != nil {
		fmt.Fprintf(e.stderr, "error parsing DATABASE_URL: %v\n", err)
		return exitSystem
	}

	ownerUser := ""
	if migURL.User != nil {
		ownerUser = migURL.User.Username()
	}
	appUser := ""
	appPass := ""
	if appURL.User != nil {
		appUser = appURL.User.Username()
		appPass, _ = appURL.User.Password()
	}
	if ownerUser == "" || appUser == "" || appUser == ownerUser {
		return exitOK
	}

	dbName := strings.TrimPrefix(migURL.Path, "/")
	if dbName == "" {
		dbName = strings.TrimPrefix(appURL.Path, "/")
	}
	if dbName == "" {
		return exitOK
	}

	conn, err := sql.Open("postgres", migDSN)
	if err != nil {
		fmt.Fprintf(e.stderr, "error opening migrations database: %v\n", err)
		return exitSystem
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := conn.PingContext(ctx); err != nil {
		fmt.Fprintf(e.stderr, "error connecting to migrations database: %v\n", err)
		return exitSystem
	}

	var exists bool
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, appUser).Scan(&exists); err != nil {
		fmt.Fprintf(e.stderr, "error checking role %s: %v\n", appUser, err)
		return exitSystem
	}
	if !exists {
		stmt := fmt.Sprintf(
			`CREATE ROLE %s LOGIN PASSWORD %s NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT`,
			pq.QuoteIdentifier(appUser),
			pq.QuoteLiteral(appPass),
		)
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			fmt.Fprintf(e.stderr, "error creating role %s: %v\n", appUser, err)
			return exitSystem
		}
		fmt.Fprintf(e.stdout, "Created runtime database role %s\n", appUser)
	}

	qApp := pq.QuoteIdentifier(appUser)
	qOwner := pq.QuoteIdentifier(ownerUser)
	qDB := pq.QuoteIdentifier(dbName)
	grants := []string{
		fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, qDB, qApp),
		fmt.Sprintf(`GRANT USAGE ON SCHEMA public TO %s`, qApp),
		fmt.Sprintf(`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO %s`, qApp),
		fmt.Sprintf(`GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO %s`, qApp),
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %s`, qOwner, qApp),
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO %s`, qOwner, qApp),
	}
	for _, stmt := range grants {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			fmt.Fprintf(e.stderr, "error applying role grants: %v\n", err)
			return exitSystem
		}
	}
	return exitOK
}

func (e *cliEnv) printMigrateHelp() {
	fmt.Fprint(e.stdout, `Usage:
  senddock-cli migrate <up|down|status|ensure-role> [--dir <path>]

Uses MIGRATIONS_DATABASE_URL when set, falling back to DATABASE_URL.

Examples:
  senddock-cli migrate status
  senddock-cli migrate up
  senddock-cli migrate ensure-role
`)
}

func (e *cliEnv) runHealth(args []string) int {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	asJSON := fs.Bool("json", false, "output as JSON")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "Usage: senddock-cli health [--json]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	dbStatus := "ok"
	dbErr := ""
	healthy := true

	conn, err := e.openDB()
	if err != nil {
		dbStatus = "error"
		dbErr = err.Error()
		healthy = false
	} else {
		conn.Close()
	}

	redisStatus := "not_configured"
	redisErr := ""
	if redisURL := strings.TrimSpace(e.getenv("REDIS_URL")); redisURL != "" {
		opts, parseErr := redis.ParseURL(redisURL)
		if parseErr != nil {
			redisStatus = "error"
			redisErr = parseErr.Error()
			healthy = false
		} else {
			client := redis.NewClient(opts)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			pingErr := client.Ping(ctx).Err()
			cancel()
			_ = client.Close()
			if pingErr != nil {
				redisStatus = "error"
				redisErr = pingErr.Error()
				healthy = false
			} else {
				redisStatus = "ok"
			}
		}
	}

	if *asJSON {
		out := map[string]any{
			"status":   "ok",
			"postgres": dbStatus,
			"redis":    redisStatus,
		}
		if !healthy {
			out["status"] = "unhealthy"
		}
		if dbErr != "" {
			out["postgres_error"] = dbErr
		}
		if redisErr != "" {
			out["redis_error"] = redisErr
		}
		_ = e.writeJSON(out)
		if !healthy {
			return exitSystem
		}
		return exitOK
	}

	fmt.Fprintf(e.stdout, "postgres: %s\n", dbStatus)
	if dbErr != "" {
		fmt.Fprintf(e.stdout, "  error: %s\n", dbErr)
	}
	fmt.Fprintf(e.stdout, "redis:    %s\n", redisStatus)
	if redisErr != "" {
		fmt.Fprintf(e.stdout, "  error: %s\n", redisErr)
	}
	if !healthy {
		return exitSystem
	}
	return exitOK
}

func (e *cliEnv) runVersion(args []string) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	asJSON := fs.Bool("json", false, "output as JSON")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "Usage: senddock-cli version [--json]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	if *asJSON {
		return e.writeJSON(map[string]string{"version": version.Version})
	}
	fmt.Fprintf(e.stdout, "senddock-cli %s\n", version.Version)
	return exitOK
}

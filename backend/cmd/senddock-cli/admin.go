package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/service"
	"golang.org/x/crypto/bcrypt"
)

func (e *cliEnv) runAdmin(args []string) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		e.printAdminHelp()
		return exitOK
	}

	switch args[0] {
	case "create":
		return e.runAdminCreate(args[1:])
	case "reset-password":
		return e.runAdminResetPassword(args[1:])
	case "list":
		return e.runAdminList(args[1:])
	default:
		fmt.Fprintf(e.stderr, "unknown admin subcommand %q\n\n", args[0])
		e.printAdminHelp()
		return exitUsage
	}
}

func (e *cliEnv) printAdminHelp() {
	fmt.Fprint(e.stdout, `Usage:
  senddock-cli admin <subcommand> [flags]

Subcommands:
  create          Create an admin account and default workspace non-interactively
  reset-password  Reset an existing user's password and revoke active sessions
  list            List workspace owners and admins

Examples:
  senddock-cli admin create --email admin@example.com --name "Admin"
  echo "NewStrongPass1!" | senddock-cli admin reset-password --email admin@example.com --yes
  senddock-cli admin list --json
`)
}

func (e *cliEnv) runAdminCreate(args []string) int {
	fs := flag.NewFlagSet("admin create", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	email := fs.String("email", "", "admin email address (required)")
	name := fs.String("name", "", "display name (defaults to email local part)")
	password := fs.String("password", "", "password (reads from stdin if omitted)")
	asJSON := fs.Bool("json", false, "output as JSON")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "Usage: senddock-cli admin create --email <email> [--name <name>] [--password <pass>] [--json]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	addr := strings.ToLower(strings.TrimSpace(*email))
	if addr == "" || !strings.Contains(addr, "@") {
		fmt.Fprintln(e.stderr, "error: valid --email is required")
		return exitUsage
	}

	pw := *password
	if pw == "" {
		var err error
		pw, err = e.readLine("Password: ")
		if err != nil {
			fmt.Fprintf(e.stderr, "error reading password: %v\n", err)
			return exitSystem
		}
	}
	if len(pw) < 8 {
		fmt.Fprintln(e.stderr, "error: password must be at least 8 characters")
		return exitUsage
	}

	displayName := strings.TrimSpace(*name)
	if displayName == "" {
		displayName = strings.SplitN(addr, "@", 2)[0]
	}

	conn, err := e.openDB()
	if err != nil {
		fmt.Fprintf(e.stderr, "error connecting to database: %v\n", err)
		return exitSystem
	}
	defer conn.Close()

	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		fmt.Fprintf(e.stderr, "error hashing password: %v\n", err)
		return exitSystem
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		fmt.Fprintf(e.stderr, "error starting transaction: %v\n", err)
		return exitSystem
	}
	defer tx.Rollback()

	q := db.New(tx)
	user, err := q.CreateUser(ctx, db.CreateUserParams{
		Email:        addr,
		PasswordHash: sql.NullString{String: string(hash), Valid: true},
		Name:         displayName,
	})
	if err != nil {
		fmt.Fprintf(e.stderr, "error creating user: %v\n", err)
		return exitSystem
	}

	ws, err := q.CreateWorkspace(ctx, db.CreateWorkspaceParams{
		Name:      displayName + "'s Workspace",
		CreatedBy: user.ID,
	})
	if err != nil {
		fmt.Fprintf(e.stderr, "error creating workspace: %v\n", err)
		return exitSystem
	}

	if _, err := q.AddWorkspaceMember(ctx, db.AddWorkspaceMemberParams{
		WorkspaceID: ws.ID,
		UserID:      user.ID,
		Role:        service.WorkspaceRoleOwner,
	}); err != nil {
		fmt.Fprintf(e.stderr, "error assigning workspace owner role: %v\n", err)
		return exitSystem
	}

	if err := tx.Commit(); err != nil {
		fmt.Fprintf(e.stderr, "error committing transaction: %v\n", err)
		return exitSystem
	}

	if *asJSON {
		return e.writeJSON(map[string]any{
			"user_id":      user.ID.String(),
			"email":        user.Email,
			"name":         user.Name,
			"workspace_id": ws.ID.String(),
			"role":         service.WorkspaceRoleOwner,
		})
	}

	fmt.Fprintf(e.stdout, "Created admin %s (%s)\nWorkspace: %s (%s)\n", user.Email, user.ID, ws.Name, ws.ID)
	return exitOK
}

func (e *cliEnv) runAdminResetPassword(args []string) int {
	fs := flag.NewFlagSet("admin reset-password", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	email := fs.String("email", "", "user email address (required)")
	password := fs.String("password", "", "new password (reads from stdin if omitted)")
	yes := fs.Bool("yes", false, "skip confirmation prompt")
	asJSON := fs.Bool("json", false, "output as JSON")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "Usage: senddock-cli admin reset-password --email <email> [--password <pass>] [--yes] [--json]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	addr := strings.ToLower(strings.TrimSpace(*email))
	if addr == "" || !strings.Contains(addr, "@") {
		fmt.Fprintln(e.stderr, "error: valid --email is required")
		return exitUsage
	}

	pw := *password
	if pw == "" {
		var err error
		pw, err = e.readLine("New password: ")
		if err != nil {
			fmt.Fprintf(e.stderr, "error reading password: %v\n", err)
			return exitSystem
		}
	}
	if len(pw) < 8 {
		fmt.Fprintln(e.stderr, "error: password must be at least 8 characters")
		return exitUsage
	}

	if !*yes {
		ok, err := e.confirm(fmt.Sprintf("Reset password and revoke all sessions for %s?", addr))
		if err != nil {
			fmt.Fprintf(e.stderr, "error reading confirmation: %v\n", err)
			return exitSystem
		}
		if !ok {
			fmt.Fprintln(e.stderr, "aborted")
			return exitUsage
		}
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
	user, err := q.GetUserByEmail(ctx, addr)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fmt.Fprintf(e.stderr, "error: user %s not found\n", addr)
			return exitUsage
		}
		fmt.Fprintf(e.stderr, "error loading user: %v\n", err)
		return exitSystem
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		fmt.Fprintf(e.stderr, "error hashing password: %v\n", err)
		return exitSystem
	}

	if err := q.UpdateUserPassword(ctx, db.UpdateUserPasswordParams{
		ID:           user.ID,
		PasswordHash: sql.NullString{String: string(hash), Valid: true},
	}); err != nil {
		fmt.Fprintf(e.stderr, "error updating password: %v\n", err)
		return exitSystem
	}

	if err := q.DeleteUserRefreshTokens(ctx, user.ID); err != nil {
		fmt.Fprintf(e.stderr, "error revoking refresh tokens: %v\n", err)
		return exitSystem
	}

	if *asJSON {
		return e.writeJSON(map[string]any{
			"user_id":          user.ID.String(),
			"email":            user.Email,
			"sessions_revoked": true,
		})
	}

	fmt.Fprintf(e.stdout, "Password reset for %s (%s); all active refresh tokens revoked.\n", user.Email, user.ID)
	return exitOK
}

type adminListEntry struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	CreatedAt string `json:"created_at"`
}

func (e *cliEnv) runAdminList(args []string) int {
	fs := flag.NewFlagSet("admin list", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	asJSON := fs.Bool("json", false, "output as JSON")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "Usage: senddock-cli admin list [--json]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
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

	rows, err := conn.QueryContext(ctx, `
		SELECT DISTINCT ON (u.id) u.id, u.email, u.name, wm.role, u.created_at
		FROM users u
		JOIN workspace_members wm ON wm.user_id = u.id
		WHERE wm.role IN ('owner', 'admin')
		ORDER BY u.id, CASE wm.role WHEN 'owner' THEN 0 ELSE 1 END
	`)
	if err != nil {
		fmt.Fprintf(e.stderr, "error querying admins: %v\n", err)
		return exitSystem
	}
	defer rows.Close()

	admins := make([]adminListEntry, 0)
	for rows.Next() {
		var id, email, name, role string
		var createdAt time.Time
		if err := rows.Scan(&id, &email, &name, &role, &createdAt); err != nil {
			fmt.Fprintf(e.stderr, "error scanning row: %v\n", err)
			return exitSystem
		}
		admins = append(admins, adminListEntry{
			ID:        id,
			Email:     email,
			Name:      name,
			Role:      role,
			CreatedAt: createdAt.UTC().Format(time.RFC3339),
		})
	}
	if err := rows.Err(); err != nil {
		fmt.Fprintf(e.stderr, "error reading rows: %v\n", err)
		return exitSystem
	}

	if *asJSON {
		return e.writeJSON(map[string]any{"admins": admins})
	}

	if len(admins) == 0 {
		fmt.Fprintln(e.stdout, "No admin users found.")
		return exitOK
	}

	tw := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tEMAIL\tNAME\tROLE\tCREATED")
	for _, a := range admins {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", a.ID, a.Email, a.Name, a.Role, a.CreatedAt)
	}
	tw.Flush()
	return exitOK
}

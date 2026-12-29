package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/senddock/senddock/internal/db"
	"github.com/google/uuid"
)

type ProjectService struct {
	queries   *db.Queries
	encSecret string
	keyring   *Keyring
	quota     QuotaGate
}

func NewProjectService(queries *db.Queries, encSecret string) *ProjectService {
	return &ProjectService{queries: queries, encSecret: encSecret}
}

func (s *ProjectService) SetKeyring(kr *Keyring) {
	s.keyring = kr
}

func (s *ProjectService) encryptSecret(plaintext string) (string, error) {
	if s.keyring != nil {
		return s.keyring.Encrypt(plaintext)
	}
	return Encrypt(plaintext, s.encSecret)
}

func (s *ProjectService) SetQuotaGate(g QuotaGate) {
	s.quota = g
}

func (s *ProjectService) Create(ctx context.Context, userID, workspaceID, name, description string) (db.Project, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return db.Project{}, errors.New("invalid user id")
	}

	wid, err := uuid.Parse(workspaceID)
	if err != nil {
		return db.Project{}, errors.New("invalid workspace id")
	}

	member, err := s.queries.GetWorkspaceMember(ctx, db.GetWorkspaceMemberParams{
		WorkspaceID: wid,
		UserID:      uid,
	})
	if err != nil {
		return db.Project{}, ErrWorkspaceForbidden
	}
	if !RoleHasCapability(member.Role, CapProjectSettings) {
		return db.Project{}, ErrCapabilityForbidden
	}

	if s.quota != nil {
		if err := s.quota.AllowProject(ctx, workspaceID); err != nil {
			return db.Project{}, fmt.Errorf("%w: %v", ErrQuotaExceeded, err)
		}
	}

	project, err := s.queries.CreateProject(ctx, db.CreateProjectParams{
		WorkspaceID: wid,
		UserID:      uid,
		Name:        name,
		Description: sql.NullString{String: description, Valid: description != ""},
	})

	if err != nil {
		return db.Project{}, err
	}

	return project, nil
}

func (s *ProjectService) ListByWorkspace(ctx context.Context, workspaceID, userID string) ([]db.Project, error) {
	wid, err := uuid.Parse(workspaceID)
	if err != nil {
		return nil, errors.New("invalid workspace id")
	}
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, errors.New("invalid user id")
	}
	return s.queries.GetProjectsByWorkspaceForUser(ctx, db.GetProjectsByWorkspaceForUserParams{
		WorkspaceID: wid,
		UserID:      uid,
	})
}

func (s *ProjectService) Update(ctx context.Context, projectID, userID, name, description string) (db.Project, error) {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return db.Project{}, errors.New("invalid project id")
	}

	uid, err := uuid.Parse(userID)
	if err != nil {
		return db.Project{}, errors.New("invalid user id")
	}

	return s.queries.UpdateProject(ctx, db.UpdateProjectParams{
		ID:          pid,
		UserID:      uid,
		Name:        name,
		Description: sql.NullString{String: description, Valid: description != ""},
	})
}

func (s *ProjectService) ListByUser(ctx context.Context, userID string) ([]db.Project, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, errors.New("invalid user id")
	}

	return s.queries.GetProjectsByUserID(ctx, uid)
}

func (s *ProjectService) GetByID(ctx context.Context, projectID, userID string) (db.Project, error) {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return db.Project{}, errors.New("invalid project id")
	}

	uid, err := uuid.Parse(userID)
	if err != nil {
		return db.Project{}, errors.New("invalid user id")
	}

	return s.queries.GetProjectByID(ctx, db.GetProjectByIDParams{
		ID:     pid,
		UserID: uid,
	})
}

var ErrSMTPPasswordRequired = errors.New("smtp_password is required")
var ErrBounceIMAPPasswordRequired = errors.New("password is required to enable IMAP")

func (s *ProjectService) UpdateSMTP(ctx context.Context, projectID, userID, smtpHost string, smtpPort int32, smtpUser, smtpPassword, fromName, fromEmail string, allowInsecureTLS bool) (db.Project, error) {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return db.Project{}, errors.New("invalid project id")
	}

	uid, err := uuid.Parse(userID)
	if err != nil {
		return db.Project{}, errors.New("invalid user id")
	}

	current, err := s.queries.GetProjectByID(ctx, db.GetProjectByIDParams{ID: pid, UserID: uid})
	if err != nil {
		return db.Project{}, errors.New("project not found")
	}

	encryptedPass := current.SmtpPasswordEncrypted.String
	if smtpPassword != "" {
		enc, err := s.encryptSecret(smtpPassword)
		if err != nil {
			return db.Project{}, errors.New("failed to encrypt smtp password")
		}
		encryptedPass = enc
	} else if !current.SmtpPasswordEncrypted.Valid || encryptedPass == "" {
		return db.Project{}, ErrSMTPPasswordRequired
	}

	return s.queries.UpdateProjectSMTP(ctx, db.UpdateProjectSMTPParams{
		ID:                    pid,
		UserID:                uid,
		SmtpHost:              sql.NullString{String: smtpHost, Valid: smtpHost != ""},
		SmtpPort:              sql.NullInt32{Int32: smtpPort, Valid: smtpPort != 0},
		SmtpUser:              sql.NullString{String: smtpUser, Valid: smtpUser != ""},
		SmtpPasswordEncrypted: sql.NullString{String: encryptedPass, Valid: encryptedPass != ""},
		FromName:              sql.NullString{String: fromName, Valid: fromName != ""},
		FromEmail:             sql.NullString{String: fromEmail, Valid: fromEmail != ""},
		SmtpAllowInsecureTls:  allowInsecureTLS,
	})
}

func (s *ProjectService) SetUnsubscribeTemplate(ctx context.Context, projectID, userID, templateID string) (db.Project, error) {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return db.Project{}, errors.New("invalid project id")
	}

	uid, err := uuid.Parse(userID)
	if err != nil {
		return db.Project{}, errors.New("invalid user id")
	}

	target := uuid.NullUUID{}
	if templateID != "" {
		tid, err := uuid.Parse(templateID)
		if err != nil {
			return db.Project{}, errors.New("invalid template id")
		}
		template, err := s.queries.GetTemplateByID(ctx, db.GetTemplateByIDParams{ID: tid, ProjectID: pid})
		if err != nil {
			return db.Project{}, errors.New("template not found")
		}
		if template.Type != "page" {
			return db.Project{}, errors.New("template must be a page template")
		}
		target = uuid.NullUUID{UUID: tid, Valid: true}
	}

	return s.queries.UpdateProjectUnsubscribeTemplate(ctx, db.UpdateProjectUnsubscribeTemplateParams{
		ID:                    pid,
		UserID:                uid,
		UnsubscribeTemplateID: target,
	})
}

func (s *ProjectService) Delete(ctx context.Context, projectID, userID string) error {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return errors.New("invalid project id")
	}

	uid, err := uuid.Parse(userID)
	if err != nil {
		return errors.New("invalid user id")
	}

	return s.queries.DeleteProject(ctx, db.DeleteProjectParams{
		ID:     pid,
		UserID: uid,
	})
}

func (s *ProjectService) UpdateBounceIMAP(ctx context.Context, projectID, userID, host string, port int32, user, password, folder string, enabled bool) (db.Project, error) {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return db.Project{}, errors.New("invalid project id")
	}
	uid, err := uuid.Parse(userID)
	if err != nil {
		return db.Project{}, errors.New("invalid user id")
	}

	current, err := s.queries.GetProjectByID(ctx, db.GetProjectByIDParams{ID: pid, UserID: uid})
	if err != nil {
		return db.Project{}, errors.New("project not found")
	}

	encrypted := current.BounceImapPasswordEncrypted
	if password != "" {
		enc, err := s.encryptSecret(password)
		if err != nil {
			return db.Project{}, err
		}
		encrypted = sql.NullString{String: enc, Valid: true}
	} else if enabled && (!current.BounceImapPasswordEncrypted.Valid || current.BounceImapPasswordEncrypted.String == "") {
		return db.Project{}, ErrBounceIMAPPasswordRequired
	}

	hostNS := sql.NullString{}
	if host != "" {
		hostNS = sql.NullString{String: host, Valid: true}
	}
	portNS := sql.NullInt32{}
	if port != 0 {
		portNS = sql.NullInt32{Int32: port, Valid: true}
	}
	userNS := sql.NullString{}
	if user != "" {
		userNS = sql.NullString{String: user, Valid: true}
	}
	if folder == "" {
		folder = "INBOX"
	}

	return s.queries.UpdateBounceIMAP(ctx, db.UpdateBounceIMAPParams{
		ID:                          pid,
		UserID:                      uid,
		BounceImapHost:              hostNS,
		BounceImapPort:              portNS,
		BounceImapUser:              userNS,
		BounceImapPasswordEncrypted: encrypted,
		BounceImapFolder:            folder,
		BounceImapEnabled:           enabled,
	})
}

func (s *ProjectService) RotateBounceToken(ctx context.Context, projectID, userID string) (db.Project, error) {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return db.Project{}, errors.New("invalid project id")
	}
	uid, err := uuid.Parse(userID)
	if err != nil {
		return db.Project{}, errors.New("invalid user id")
	}
	return s.queries.RotateBounceToken(ctx, db.RotateBounceTokenParams{ID: pid, UserID: uid})
}

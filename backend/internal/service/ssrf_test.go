package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/netguard"
)

func TestDeliverSMTPWithGuardBlocksPrivate(t *testing.T) {
	guard := netguard.NewPolicy(func() bool { return false }, nil)

	err := deliverSMTP(
		context.Background(),
		guard,
		uuid.New(),
		"127.0.0.1",
		"127.0.0.1:2525",
		"user",
		"pass",
		"from@example.com",
		"to@example.com",
		[]byte("Subject: test\r\n\r\nhi"),
		false,
		time.Second,
		2*time.Second,
		false,
	)
	if !errors.Is(err, netguard.ErrPrivateDestination) {
		t.Fatalf("err = %v, want ErrPrivateDestination", err)
	}
}

func TestBounceIMAPPollerBlocksPrivate(t *testing.T) {
	poller := NewBounceIMAPPoller(nil, nil, nil, "secret")
	poller.SetGuard(netguard.NewPolicy(func() bool { return false }, nil))

	project := db.Project{
		ID:                          uuid.New(),
		BounceImapHost:              sql.NullString{String: "169.254.169.254", Valid: true},
		BounceImapPort:              sql.NullInt32{Int32: 993, Valid: true},
		BounceImapUser:              sql.NullString{String: "bounce@example.com", Valid: true},
		BounceImapPasswordEncrypted: sql.NullString{String: "pass", Valid: true},
		BounceImapFolder:            "INBOX",
	}

	err := poller.pollProject(context.Background(), project)
	if !errors.Is(err, netguard.ErrPrivateDestination) {
		t.Fatalf("err = %v, want ErrPrivateDestination", err)
	}
}

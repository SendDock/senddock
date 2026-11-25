package service

import (
	"errors"
	"strings"
	"testing"
)

func TestParseEncryptionKeysPrecedence(t *testing.T) {
	k1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	k2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	jwt := "cccccccccccccccccccccccccccccccc"

	keys, fallback := ParseEncryptionKeys(k1+", "+k2, k2, jwt)
	if fallback || len(keys) != 2 || keys[0] != k1 || keys[1] != k2 {
		t.Fatalf("ENCRYPTION_KEYS precedence failed: keys=%v fallback=%v", keys, fallback)
	}

	keys, fallback = ParseEncryptionKeys("", k2, jwt)
	if fallback || len(keys) != 1 || keys[0] != k2 {
		t.Fatalf("ENCRYPTION_KEY precedence failed: keys=%v fallback=%v", keys, fallback)
	}

	keys, fallback = ParseEncryptionKeys("", "", jwt)
	if !fallback || len(keys) != 1 || keys[0] != jwt {
		t.Fatalf("JWT_SECRET fallback failed: keys=%v fallback=%v", keys, fallback)
	}
}

func TestKeyringVersionedEncryptDecryptAndRotation(t *testing.T) {
	oldKey := "old-encryption-secret-32-chars-minimum-01"
	newKey := "new-encryption-secret-32-chars-minimum-02"

	if _, err := NewKeyring([]string{"short"}); !errors.Is(err, ErrKeyTooShort) {
		t.Fatalf("expected ErrKeyTooShort, got %v", err)
	}

	krOld, err := NewKeyring([]string{oldKey})
	if err != nil {
		t.Fatalf("NewKeyring(old): %v", err)
	}

	legacyCT, err := Encrypt("smtp-legacy-pass", oldKey)
	if err != nil {
		t.Fatalf("legacy Encrypt: %v", err)
	}
	if strings.HasPrefix(legacyCT, ciphertextVersionPrefix) {
		t.Fatalf("legacy ciphertext should not have v1 prefix: %s", legacyCT)
	}

	v1OldCT, err := krOld.Encrypt("smtp-v1-old-pass")
	if err != nil {
		t.Fatalf("krOld.Encrypt: %v", err)
	}
	if !strings.HasPrefix(v1OldCT, ciphertextVersionPrefix) {
		t.Fatalf("versioned ciphertext missing v1 prefix: %s", v1OldCT)
	}

	pt, needsRe, err := krOld.DecryptWithStatus(legacyCT)
	if err != nil || pt != "smtp-legacy-pass" || !needsRe {
		t.Fatalf("legacy decrypt = (%q, %v, %v), want (smtp-legacy-pass, true, nil)", pt, needsRe, err)
	}

	pt, needsRe, err = krOld.DecryptWithStatus(v1OldCT)
	if err != nil || pt != "smtp-v1-old-pass" || needsRe {
		t.Fatalf("current decrypt = (%q, %v, %v), want (smtp-v1-old-pass, false, nil)", pt, needsRe, err)
	}

	krRotated, err := NewKeyring([]string{newKey, oldKey})
	if err != nil {
		t.Fatalf("NewKeyring(rotated): %v", err)
	}

	pt, needsRe, err = krRotated.DecryptWithStatus(v1OldCT)
	if err != nil || pt != "smtp-v1-old-pass" || !needsRe {
		t.Fatalf("rotated decrypt of old v1 = (%q, %v, %v), want (smtp-v1-old-pass, true, nil)", pt, needsRe, err)
	}

	pt, needsRe, err = krRotated.DecryptWithStatus(legacyCT)
	if err != nil || pt != "smtp-legacy-pass" || !needsRe {
		t.Fatalf("rotated decrypt of legacy = (%q, %v, %v), want (smtp-legacy-pass, true, nil)", pt, needsRe, err)
	}

	reencrypted, err := krRotated.Encrypt(pt)
	if err != nil {
		t.Fatalf("re-encrypt: %v", err)
	}

	krNewOnly, err := NewKeyring([]string{newKey})
	if err != nil {
		t.Fatalf("NewKeyring(newOnly): %v", err)
	}

	pt, needsRe, err = krNewOnly.DecryptWithStatus(reencrypted)
	if err != nil || pt != "smtp-legacy-pass" || needsRe {
		t.Fatalf("newOnly decrypt of reencrypted = (%q, %v, %v), want (smtp-legacy-pass, false, nil)", pt, needsRe, err)
	}

	if _, _, err := krNewOnly.DecryptWithStatus(v1OldCT); !errors.Is(err, ErrDecryptionFailed) {
		t.Fatalf("expected ErrDecryptionFailed for dropped key, got %v", err)
	}
}

func TestKeyringExplicitKeyIDs(t *testing.T) {
	kr1, err := NewKeyring([]string{"k2:new-secret-with-more-than-32-characters-ok", "k1:old-secret-with-more-than-32-characters-ok"})
	if err != nil {
		t.Fatalf("NewKeyring explicit ids: %v", err)
	}
	if kr1.PrimaryID() != "k2" {
		t.Fatalf("PrimaryID = %q, want k2", kr1.PrimaryID())
	}
	ct, err := kr1.Encrypt("secret-value")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !strings.HasPrefix(ct, "v1:k2:") {
		t.Fatalf("ciphertext = %q, want prefix v1:k2:", ct)
	}
	pt, needsRe, err := kr1.DecryptWithStatus(ct)
	if err != nil || pt != "secret-value" || needsRe {
		t.Fatalf("DecryptWithStatus = (%q, %v, %v)", pt, needsRe, err)
	}
}

func TestLinkSignatureGraceWindow(t *testing.T) {
	oldJWT := "old-jwt-secret-that-is-at-least-32-chars"
	newJWT := "new-jwt-secret-that-is-at-least-32-chars"

	oldSvc := &EmailService{encSecret: oldJWT}
	unsubTok := oldSvc.signUnsub("proj-1", "sub-1")
	nlTok := oldSvc.signUnsubNewsletter("proj-1", "sub-1", "nl-1")
	clickTok := oldSvc.signClickToken("log-1", "https://example.com/a")

	rotatedSvc := &EmailService{encSecret: newJWT}
	rotatedSvc.SetPreviousSignSecret(oldJWT)

	if !rotatedSvc.verifyUnsubToken("proj-1", "sub-1", unsubTok) {
		t.Error("expected old unsubscribe token to verify during grace window")
	}
	if !rotatedSvc.verifyUnsubNewsletterToken("proj-1", "sub-1", "nl-1", nlTok) {
		t.Error("expected old newsletter unsubscribe token to verify during grace window")
	}
	if !rotatedSvc.VerifyClickToken("log-1", "https://example.com/a", clickTok) {
		t.Error("expected old click token to verify during grace window")
	}

	newUnsubTok := rotatedSvc.signUnsub("proj-1", "sub-1")
	if !rotatedSvc.verifyUnsubToken("proj-1", "sub-1", newUnsubTok) {
		t.Error("expected new unsubscribe token to verify")
	}

	rotatedSvc.SetPreviousSignSecret("")
	if rotatedSvc.verifyUnsubToken("proj-1", "sub-1", unsubTok) {
		t.Error("expected old unsubscribe token to fail after grace window ends")
	}
	if rotatedSvc.VerifyClickToken("log-1", "https://example.com/a", clickTok) {
		t.Error("expected old click token to fail after grace window ends")
	}
}

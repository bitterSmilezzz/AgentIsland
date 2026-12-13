package provider

import (
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// Rust-generated container from the golden: Go must decrypt it byte for byte.
func TestRustContainerDecryptsInGo(t *testing.T) {
	hexText, err := os.ReadFile("testdata/container.hex")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	container, err := hex.DecodeString(strings.TrimSpace(string(hexText)))
	if err != nil {
		t.Fatalf("golden is not hex: %v", err)
	}
	plain, err := DecryptBackup(container, "correct horse")
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	want := `{"schema_version":1,"profiles":[]}`
	if string(plain) != want {
		t.Fatalf("plaintext differs: got %q want %q", plain, want)
	}
}

func TestEncryptRoundTripHidesPlaintext(t *testing.T) {
	secret := []byte(`{"profile":"acme","env":"ACME_API_KEY"}`)
	container, err := EncryptBackup(secret, "correct horse")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if strings.Contains(string(container), "ACME_API_KEY") {
		t.Fatalf("plaintext leaked into container")
	}
	if string(container[:4]) != backupMagic {
		t.Fatalf("bad magic: %q", container[:4])
	}
	plain, err := DecryptBackup(container, "correct horse")
	if err != nil || string(plain) != string(secret) {
		t.Fatalf("round trip: %q %v", plain, err)
	}
}

func TestWrongPassphraseAndTamperFailTheSameWay(t *testing.T) {
	container, err := EncryptBackup([]byte("top secret payload"), "right")
	if err != nil {
		t.Fatal(err)
	}
	_, wrongErr := DecryptBackup(container, "wrong")
	backup, ok := wrongErr.(BackupError)
	if !ok || backup.Code != "decrypt_failed" {
		t.Fatalf("wrong passphrase: %v", wrongErr)
	}
	tampered := append([]byte{}, container...)
	tampered[len(tampered)-1] ^= 0x01
	_, tamperErr := DecryptBackup(tampered, "right")
	backup, ok = tamperErr.(BackupError)
	if !ok || backup.Code != "decrypt_failed" {
		t.Fatalf("tampered: %v", tamperErr)
	}
	if wrongErr.Error() != tamperErr.Error() {
		t.Fatalf("errors must be indistinguishable: %q vs %q", wrongErr, tamperErr)
	}
}

func TestContainerValidation(t *testing.T) {
	if _, err := DecryptBackup([]byte("short"), "pw"); err == nil {
		t.Fatalf("short container accepted")
	}
	if _, err := DecryptBackup([]byte("XXXX"+strings.Repeat("a", 60)), "pw"); err == nil {
		t.Fatalf("bad magic accepted")
	}
	bad := append([]byte{backupMagic[0], backupMagic[1], backupMagic[2], backupMagic[3], 9}, make([]byte, 60)...)
	if _, err := DecryptBackup(bad, "pw"); err == nil {
		t.Fatalf("bad version accepted")
	}
	if _, err := EncryptBackup([]byte("x"), ""); err == nil {
		t.Fatalf("empty passphrase accepted")
	}
}

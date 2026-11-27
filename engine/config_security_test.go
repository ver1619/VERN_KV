package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 8: Config & Security (kv_vault) Stress Tests
// ──────────────────────────────────────────────────────────────────────────────

// TestConfigParseAllSections creates a fully populated .config file and verifies
// that every section and field is correctly parsed into the Config struct.
func TestConfigParseAllSections(t *testing.T) {
	configContent := `
[MEMTABLE]
Size Limit = 8 MB

[WAL]
Sync Mode = per-write fsync
WAL Directory = wal_data

[STORAGE]
Block Size = 8 KB
Compression = Zlib

[COMPACTION]
L0 Trigger = 6
L1 Max Bytes = 64 MB
`

	cfg, err := ParseConfigFile(configContent)
	if err != nil {
		t.Fatalf("ParseConfigFile failed: %v", err)
	}

	if cfg.MemtableSizeLimit != 8*1024*1024 {
		t.Fatalf("expected MemtableSizeLimit 8MB, got %d", cfg.MemtableSizeLimit)
	}
	if !cfg.SyncWrites {
		t.Fatalf("expected SyncWrites true for per-write mode")
	}
	if cfg.WalDir != "wal_data" {
		t.Fatalf("expected WalDir 'wal_data', got '%s'", cfg.WalDir)
	}
	if cfg.BlockSize != 8*1024 {
		t.Fatalf("expected BlockSize 8KB, got %d", cfg.BlockSize)
	}
	if cfg.CompressionType != 1 {
		t.Fatalf("expected CompressionType 1 (Zlib), got %d", cfg.CompressionType)
	}
	if cfg.L0CompactionTrigger != 6 {
		t.Fatalf("expected L0CompactionTrigger 6, got %d", cfg.L0CompactionTrigger)
	}
	if cfg.L1MaxBytes != 64*1024*1024 {
		t.Fatalf("expected L1MaxBytes 64MB, got %d", cfg.L1MaxBytes)
	}
}

// TestConfigHumanSizeParser verifies ParseHumanSize parsing for KB, MB, GB.
func TestConfigHumanSizeParser(t *testing.T) {
	tests := []struct {
		input string
		want  int64
	}{
		{"1024", 1024},
		{"4 KB", 4 * 1024},
		{"16 MB", 16 * 1024 * 1024},
		{"2 GB", 2 * 1024 * 1024 * 1024},
	}

	for _, tc := range tests {
		got, err := ParseHumanSize(tc.input)
		if err != nil {
			t.Fatalf("ParseHumanSize(%s) failed: %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("ParseHumanSize(%s) = %d, want %d", tc.input, got, tc.want)
		}
	}
}

// TestConfigInvalidValues tests parsing malformed config entries.
func TestConfigInvalidValues(t *testing.T) {
	configContent := `
[MEMTABLE]
Size Limit = invalid_size_string

[WAL]
Sync Mode = unknown_mode
`

	_, err := ParseConfigFile(configContent)
	if err == nil {
		t.Fatal("expected error parsing invalid config values, got nil")
	}
}

// TestVaultCreation verifies that opening a new DB creates the kv_vault/ directory.
func TestVaultCreation(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	vaultDir := filepath.Join(dir, "kv_vault")
	if info, err := os.Stat(vaultDir); os.IsNotExist(err) || !info.IsDir() {
		t.Fatalf("expected kv_vault directory to exist at %s", vaultDir)
	}
}

// TestVaultLegacyMigration verifies legacy root .config migration into kv_vault/.config.
func TestVaultLegacyMigration(t *testing.T) {
	dir := t.TempDir()

	legacyPath := filepath.Join(dir, ".config")
	legacyContent := `[WAL]
Sync Mode = per-write
`
	os.WriteFile(legacyPath, []byte(legacyContent), 0644)

	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	vaultConfigPath := filepath.Join(dir, "kv_vault", ".config")
	if _, err := os.Stat(vaultConfigPath); os.IsNotExist(err) {
		t.Fatalf("expected migrated config file at %s", vaultConfigPath)
	}

	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("expected legacy root .config to be removed after migration")
	}

	if !db.opts.SyncWrites {
		t.Fatal("expected SyncWrites = true from migrated config")
	}
}

// TestCredentialHashAndVerify tests password hashing and authentication verification in kv_vault.
func TestCredentialHashAndVerify(t *testing.T) {
	dir := t.TempDir()
	vaultDir := filepath.Join(dir, "kv_vault")
	os.MkdirAll(vaultDir, 0700)

	password := "SecretVernKVPassword123!"
	hashed := HashPassword(password)

	creds := &Credentials{
		PasswordHash: hashed,
	}

	if err := SaveCredentials(vaultDir, creds); err != nil {
		t.Fatalf("SaveCredentials failed: %v", err)
	}

	if !HasCredentials(vaultDir) {
		t.Fatal("HasCredentials should return true")
	}

	loaded, err := LoadCredentials(vaultDir)
	if err != nil {
		t.Fatalf("LoadCredentials failed: %v", err)
	}

	// Verify correct password
	if !VerifyPassword(password, loaded.PasswordHash) {
		t.Fatal("VerifyPassword failed for correct password")
	}

	// Verify wrong password
	if VerifyPassword("WrongPassword!", loaded.PasswordHash) {
		t.Fatal("VerifyPassword accepted wrong password")
	}

	// Verify per-vault key file permissions (0600) were created cleanly
	info, err := os.Stat(filepath.Join(vaultDir, ".vault.key"))
	if err != nil {
		t.Fatalf("expected .vault.key file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("expected .vault.key mode 0600, got %o", info.Mode().Perm())
	}
}

package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVaultMigrationAndCreation(t *testing.T) {
	dir := t.TempDir()

	// 1. Create a legacy root .config file
	legacyConfigPath := filepath.Join(dir, ".config")
	legacyContent := `[WAL]
Sync Mode = buffered
`
	if err := os.WriteFile(legacyConfigPath, []byte(legacyContent), 0644); err != nil {
		t.Fatalf("failed to write legacy config: %v", err)
	}

	// 2. Opening DB should trigger migration into kv_vault/.config
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("failed to open database: %v", err)
	}
	defer db.Close()

	vaultDir := filepath.Join(dir, "kv_vault")
	vaultConfigPath := filepath.Join(vaultDir, ".config")

	// Verify kv_vault directory exists
	if _, err := os.Stat(vaultDir); os.IsNotExist(err) {
		t.Fatalf("expected kv_vault directory to exist at %s", vaultDir)
	}

	// Verify vault config file exists
	if _, err := os.Stat(vaultConfigPath); os.IsNotExist(err) {
		t.Fatalf("expected migrated config file at %s", vaultConfigPath)
	}

	// Verify legacy root config file was removed/migrated
	if _, err := os.Stat(legacyConfigPath); !os.IsNotExist(err) {
		t.Fatalf("expected legacy root config file to be removed after migration")
	}

	// Verify settings were preserved from migrated config
	if db.opts.SyncWrites != false {
		t.Errorf("expected SyncWrites = false from migrated config, got true")
	}
}

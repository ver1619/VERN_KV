// Per-database authentication managing salted PBKDF2-HMAC-SHA256 passwords and AES-256-GCM encrypted credentials in kv_vault.
package engine

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	pbkdf2Iterations = 100_000
	pbkdf2SaltBytes  = 16
	pbkdf2KeyBytes   = 32
)

// Credentials holds the username and hashed password for a database.
type Credentials struct {
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
}

// HashPassword returns a salted PBKDF2-HMAC-SHA256 digest string.
func HashPassword(raw string) string {
	salt := make([]byte, pbkdf2SaltBytes)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		panic(fmt.Sprintf("crypto/rand failure while hashing password: %v", err))
	}
	dk, err := pbkdf2.Key(sha256.New, raw, salt, pbkdf2Iterations, pbkdf2KeyBytes)
	if err != nil {
		panic(fmt.Sprintf("pbkdf2 key derivation failed: %v", err))
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s",
		pbkdf2Iterations,
		hex.EncodeToString(salt),
		hex.EncodeToString(dk),
	)
}

// VerifyPassword checks if the raw password matches the stored hash in constant time.
func VerifyPassword(raw, storedHash string) bool {
	if strings.HasPrefix(storedHash, "pbkdf2-sha256$") {
		parts := strings.Split(storedHash, "$")
		if len(parts) != 4 {
			return false
		}
		iters, err := strconv.Atoi(parts[1])
		if err != nil || iters <= 0 {
			return false
		}
		salt, err := hex.DecodeString(parts[2])
		if err != nil {
			return false
		}
		expected, err := hex.DecodeString(parts[3])
		if err != nil || len(expected) == 0 {
			return false
		}
		actual, err := pbkdf2.Key(sha256.New, raw, salt, iters, len(expected))
		if err != nil {
			return false
		}
		return subtle.ConstantTimeCompare(actual, expected) == 1
	}

	// Legacy unsalted SHA-256 fallback
	h := sha256.Sum256([]byte(raw))
	actualHex := hex.EncodeToString(h[:])
	return subtle.ConstantTimeCompare([]byte(actualHex), []byte(storedHash)) == 1
}

const vaultKeyFileName = ".vault.key"

// loadOrCreateVaultKey resolves the 32-byte AES-256 key from VERNKV_MASTER_KEY or
// from a per-vault cryptographically random .vault.key file (0600).
func loadOrCreateVaultKey(vaultDir string, create bool) ([]byte, error) {
	if envSecret := os.Getenv("VERNKV_MASTER_KEY"); envSecret != "" {
		sum := sha256.Sum256([]byte(envSecret))
		return sum[:], nil
	}

	keyPath := filepath.Join(vaultDir, vaultKeyFileName)
	data, err := os.ReadFile(keyPath)
	if err == nil {
		if len(data) != pbkdf2KeyBytes {
			return nil, fmt.Errorf("vault key file is corrupted (expected %d bytes)", pbkdf2KeyBytes)
		}
		return data, nil
	}
	if !os.IsNotExist(err) || !create {
		return nil, fmt.Errorf("read vault key: %w", err)
	}

	key := make([]byte, pbkdf2KeyBytes)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generate vault key: %w", err)
	}
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		return nil, fmt.Errorf("write vault key: %w", err)
	}
	return key, nil
}

// SaveCredentials serializes credentials to JSON, encrypts with AES-256-GCM,
// and writes the result to <vaultDir>/.credentials.
func SaveCredentials(vaultDir string, creds *Credentials) error {
	plaintext, err := json.Marshal(creds)
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}

	key, err := loadOrCreateVaultKey(vaultDir, true)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("create GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return fmt.Errorf("generate nonce: %w", err)
	}

	ciphertext := gcm.Seal(nonce, nonce, plaintext, nil)

	credPath := filepath.Join(vaultDir, ".credentials")
	if err := os.WriteFile(credPath, ciphertext, 0600); err != nil {
		return fmt.Errorf("write credentials file: %w", err)
	}

	return nil
}

// LoadCredentials reads and decrypts the .credentials file from vaultDir.
// Returns (nil, nil) if the file does not exist (no auth configured).
func LoadCredentials(vaultDir string) (*Credentials, error) {
	credPath := filepath.Join(vaultDir, ".credentials")

	data, err := os.ReadFile(credPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // No credentials set — auth not configured
		}
		return nil, fmt.Errorf("read credentials file: %w", err)
	}

	key, err := loadOrCreateVaultKey(vaultDir, false)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return nil, fmt.Errorf("credentials file is corrupted (too short)")
	}

	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decrypt credentials: %w", err)
	}

	var creds Credentials
	if err := json.Unmarshal(plaintext, &creds); err != nil {
		return nil, fmt.Errorf("unmarshal credentials: %w", err)
	}

	return &creds, nil
}

// HasCredentials checks whether a .credentials file exists in the vault directory.
func HasCredentials(vaultDir string) bool {
	credPath := filepath.Join(vaultDir, ".credentials")
	_, err := os.Stat(credPath)
	return err == nil
}

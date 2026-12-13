package main

// Encrypted configuration at rest. The server keeps configuration and secret
// values in server_config/server_settings; enabling this mode seals them with
// AES-256-GCM (crypto/configvault) so a database copy does not expose
// credentials. Writes stay plaintext until the mode is turned on, and reads
// always accept mixed plaintext/ciphertext rows, so the flag is reversible.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto/configvault"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	configEncryptAction = "encrypt"
	configDecryptAction = "decrypt"
	configRotateAction  = "rotate"
)

// configCodecSetter is implemented by database engines that can seal values.
type configCodecSetter interface {
	SetConfigCodec(db.ConfigCodec)
}

// configKeyDir is the directory holding master.key: beside the server key.
func configKeyDir(cfg *config.Config) string {
	dir := filepath.Dir(cfg.KeyFile)
	if dir == "" {
		return "."
	}
	return dir
}

// resolveMasterKey loads the master key from the environment or the key file.
// create=true generates and persists a new key when neither exists; only the
// migration command is allowed to do that.
func resolveMasterKey(cfg *config.Config, create bool) (configvault.Key, string, error) {
	if key, ok, err := configvault.LoadFromEnv(); ok {
		if err != nil {
			return key, "env", err
		}
		return key, "env", nil
	}
	path := filepath.Join(configKeyDir(cfg), configvault.FileName)
	key, err := configvault.LoadFile(path)
	if err == nil {
		return key, path, nil
	}
	if !os.IsNotExist(err) {
		return key, path, err
	}
	if !create {
		return key, path, fmt.Errorf("no master key: %s is missing and %s is not set", path, configvault.EnvMasterKey)
	}
	key, err = configvault.GenerateKey()
	if err != nil {
		return key, path, err
	}
	if err := configvault.SaveFile(path, key, false); err != nil {
		return key, path, err
	}
	return key, path, nil
}

func previousMasterKeys() ([]configvault.Key, error) {
	raw := strings.TrimSpace(os.Getenv(configvault.EnvMasterKeyPrevious))
	if raw == "" {
		return nil, nil
	}
	key, err := configvault.ParseKey(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", configvault.EnvMasterKeyPrevious, err)
	}
	return []configvault.Key{key}, nil
}

func setDatabaseConfigCodec(database db.Database, codec db.ConfigCodec) error {
	setter, ok := database.(configCodecSetter)
	if !ok {
		return errors.New("this database engine does not support encrypted configuration")
	}
	setter.SetConfigCodec(codec)
	return nil
}

// configureConfigEncryption installs the codec for a running server. The mode
// is read before the codec exists (control keys are never encrypted).
func configureConfigEncryption(cfg *config.Config, database db.Database) error {
	store, ok := database.(db.ServerSettingsStore)
	if !ok {
		return nil
	}
	mode, err := store.GetServerSetting(db.ConfigEncryptionSetting)
	if err != nil {
		return fmt.Errorf("read %s: %w", db.ConfigEncryptionSetting, err)
	}
	activeKeyID, err := store.GetServerSetting(db.ConfigKeyIDSetting)
	if err != nil {
		return fmt.Errorf("read %s: %w", db.ConfigKeyIDSetting, err)
	}
	modeOn := strings.EqualFold(strings.TrimSpace(mode), "on")
	activeKeyID = strings.TrimSpace(activeKeyID)

	key, source, keyErr := resolveMasterKey(cfg, false)
	if keyErr != nil {
		if modeOn || activeKeyID != "" {
			return fmt.Errorf("configuration is encrypted (mode=%q key_id=%q) but no usable master key: %v; restore %s or set %s",
				mode, activeKeyID, keyErr, filepath.Join(configKeyDir(cfg), configvault.FileName), configvault.EnvMasterKey)
		}
		return nil
	}
	previous, err := previousMasterKeys()
	if err != nil {
		return err
	}
	codec := configvault.NewCodec(key, previous...)
	codec.EnableWrites(modeOn)
	if err := setDatabaseConfigCodec(database, codec); err != nil {
		if modeOn {
			return err
		}
		return nil
	}
	if activeKeyID != "" && !codec.AcceptsKeyID(activeKeyID) {
		return fmt.Errorf("configuration was encrypted with key %q but the loaded key is %q (from %s); set %s for the old key or run -rotate-config-key",
			activeKeyID, key.ID(), source, configvault.EnvMasterKeyPrevious)
	}
	if modeOn {
		log.Printf("Configuration encryption: ON (key %s from %s)", key.ID(), source)
	} else if activeKeyID != "" {
		log.Printf("Configuration encryption: writes plaintext, reads encrypted rows (key %s from %s)", key.ID(), source)
	}
	return nil
}

// configEncryptionReport is printed as one JSON line; it never carries secrets.
type configEncryptionReport struct {
	Action          string `json:"action"`
	Status          string `json:"status"`
	Database        string `json:"database"`
	DryRun          bool   `json:"dry_run"`
	KeyID           string `json:"key_id"`
	NewKeyID        string `json:"new_key_id,omitempty"`
	MasterKeySource string `json:"master_key_source"`
	MasterKeyPath   string `json:"master_key_path,omitempty"`
	Values          int    `json:"values"`
	Skipped         int    `json:"skipped_control_keys"`
	Backup          string `json:"backup,omitempty"`
	Note            string `json:"note,omitempty"`
}

type configCryptoOptions struct {
	Action    string
	DryRun    bool
	BackupDir string
}

// runConfigEncryptionCommand is the entry point for the one-shot flags.
func runConfigEncryptionCommand(cfg *config.Config) int {
	action := configEncryptAction
	switch {
	case runDecryptConfig:
		action = configDecryptAction
	case runRotateConfigKey:
		action = configRotateAction
	}
	report, err := encryptConfigDatabase(cfg, configCryptoOptions{
		Action:    action,
		DryRun:    configCryptoDryRun,
		BackupDir: configCryptoBackupDir,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "config encryption: %v\n", err)
		return 1
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config encryption: encode report: %v\n", err)
		return 1
	}
	fmt.Println(string(encoded))
	return 0
}

func encryptConfigDatabase(cfg *config.Config, opts configCryptoOptions) (*configEncryptionReport, error) {
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	store, ok := database.(db.ServerSettingsStore)
	if !ok {
		return nil, errors.New("this database engine does not support encrypted configuration")
	}
	if _, ok := database.(db.MigrationMarkerRecorder); !ok {
		return nil, errors.New("this database engine has no migration ledger")
	}
	activeKeyID, err := store.GetServerSetting(db.ConfigKeyIDSetting)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", db.ConfigKeyIDSetting, err)
	}
	activeKeyID = strings.TrimSpace(activeKeyID)

	report := &configEncryptionReport{
		Action:          opts.Action,
		Status:          "ok",
		Database:        config.RedactedDBPath(cfg.DBPath),
		DryRun:          opts.DryRun,
		MasterKeySource: "keyfile",
	}
	switch opts.Action {
	case configEncryptAction:
		err = runConfigEncrypt(cfg, database, store, report, opts, activeKeyID)
	case configDecryptAction:
		err = runConfigDecrypt(cfg, database, store, report, opts)
	case configRotateAction:
		err = runConfigRotate(cfg, database, store, report, opts)
	default:
		err = fmt.Errorf("unknown action %q", opts.Action)
	}
	if err != nil {
		return nil, err
	}
	if report.MasterKeySource != "env" {
		report.MasterKeyPath = filepath.Join(configKeyDir(cfg), configvault.FileName)
	}
	return report, nil
}

func runConfigEncrypt(cfg *config.Config, database db.Database, store db.ServerSettingsStore, report *configEncryptionReport, opts configCryptoOptions, activeKeyID string) error {
	key, source, err := resolveMasterKey(cfg, !opts.DryRun)
	if err != nil {
		if !opts.DryRun {
			return err
		}
		// A dry run may inspect a database that has no key yet; nothing is
		// written, and the real run will generate master.key.
		if err := rewriteAllConfigValues(database, store, report, opts.DryRun); err != nil {
			return err
		}
		report.KeyID = "generated-on-run"
		report.Note = "dry run: no bytes were changed; a new master key will be generated"
		return nil
	}
	report.MasterKeySource = source
	report.KeyID = key.ID()
	previous, err := previousMasterKeys()
	if err != nil {
		return err
	}
	if activeKeyID != "" && activeKeyID != key.ID() {
		accepted := false
		for _, k := range previous {
			if k.ID() == activeKeyID {
				accepted = true
				break
			}
		}
		if !accepted {
			return fmt.Errorf("database is encrypted with key %q, not %q; run -rotate-config-key (or set %s for the old key) instead of -encrypt-config",
				activeKeyID, key.ID(), configvault.EnvMasterKeyPrevious)
		}
	}
	if !opts.DryRun {
		backup, err := backupConfigDatabase(database, opts.BackupDir)
		if err != nil {
			return err
		}
		report.Backup = backup
	}
	codec := configvault.NewCodec(key, previous...)
	codec.EnableWrites(!opts.DryRun)
	if err := setDatabaseConfigCodec(database, codec); err != nil {
		return err
	}
	if err := rewriteAllConfigValues(database, store, report, opts.DryRun); err != nil {
		return err
	}
	if opts.DryRun {
		report.Note = "dry run: no bytes were changed"
		return nil
	}
	if err := store.SetServerSetting(db.ConfigKeyIDSetting, key.ID()); err != nil {
		return fmt.Errorf("write %s: %w", db.ConfigKeyIDSetting, err)
	}
	if err := store.SetServerSetting(db.ConfigEncryptionSetting, "on"); err != nil {
		return fmt.Errorf("write %s: %w", db.ConfigEncryptionSetting, err)
	}
	return recordConfigMarker(database, "config_encryption_v1:"+key.ID(), map[string]string{
		"action": configEncryptAction, "key_id": key.ID(),
	})
}

func runConfigDecrypt(cfg *config.Config, database db.Database, store db.ServerSettingsStore, report *configEncryptionReport, opts configCryptoOptions) error {
	key, source, err := resolveMasterKey(cfg, false)
	if err != nil {
		return err
	}
	report.MasterKeySource = source
	report.KeyID = key.ID()
	previous, err := previousMasterKeys()
	if err != nil {
		return err
	}
	if !opts.DryRun {
		backup, err := backupConfigDatabase(database, opts.BackupDir)
		if err != nil {
			return err
		}
		report.Backup = backup
	}
	codec := configvault.NewCodec(key, previous...)
	codec.EnableWrites(false)
	if err := setDatabaseConfigCodec(database, codec); err != nil {
		return err
	}
	if err := rewriteAllConfigValues(database, store, report, opts.DryRun); err != nil {
		return err
	}
	if opts.DryRun {
		report.Note = "dry run: no bytes were changed"
		return nil
	}
	if err := store.SetServerSetting(db.ConfigEncryptionSetting, "off"); err != nil {
		return fmt.Errorf("write %s: %w", db.ConfigEncryptionSetting, err)
	}
	if err := store.DeleteServerSetting(db.ConfigKeyIDSetting); err != nil {
		return fmt.Errorf("delete %s: %w", db.ConfigKeyIDSetting, err)
	}
	if err := recordConfigMarker(database, "config_decryption_v1", map[string]string{
		"action": configDecryptAction, "key_id": key.ID(),
	}); err != nil {
		return err
	}
	report.Note = "values are plaintext again; keep master.key for the encrypted backups"
	return nil
}

func runConfigRotate(cfg *config.Config, database db.Database, store db.ServerSettingsStore, report *configEncryptionReport, opts configCryptoOptions) error {
	current, source, err := resolveMasterKey(cfg, false)
	if err != nil {
		return err
	}
	nextRaw := strings.TrimSpace(os.Getenv(configvault.EnvMasterKeyNext))
	if nextRaw == "" {
		return fmt.Errorf("set %s to the new master key (base64 or 64 hex) before rotating", configvault.EnvMasterKeyNext)
	}
	next, err := configvault.ParseKey(nextRaw)
	if err != nil {
		return fmt.Errorf("%s: %w", configvault.EnvMasterKeyNext, err)
	}
	if next.ID() == current.ID() {
		return fmt.Errorf("%s equals the current master key; nothing to rotate", configvault.EnvMasterKeyNext)
	}
	previous, err := previousMasterKeys()
	if err != nil {
		return err
	}
	report.MasterKeySource = source
	report.KeyID = current.ID()
	report.NewKeyID = next.ID()
	if !opts.DryRun {
		backup, err := backupConfigDatabase(database, opts.BackupDir)
		if err != nil {
			return err
		}
		report.Backup = backup
	}
	codec := configvault.NewCodec(next, append(previous, current)...)
	codec.EnableWrites(!opts.DryRun)
	if err := setDatabaseConfigCodec(database, codec); err != nil {
		return err
	}
	if err := rewriteAllConfigValues(database, store, report, opts.DryRun); err != nil {
		return err
	}
	if opts.DryRun {
		report.Note = "dry run: no bytes were changed"
		return nil
	}
	if err := store.SetServerSetting(db.ConfigKeyIDSetting, next.ID()); err != nil {
		return fmt.Errorf("write %s: %w", db.ConfigKeyIDSetting, err)
	}
	if err := store.SetServerSetting(db.ConfigEncryptionSetting, "on"); err != nil {
		return fmt.Errorf("write %s: %w", db.ConfigEncryptionSetting, err)
	}
	if source == "env" {
		report.Note = fmt.Sprintf("master key came from %s; export the new key there and restart the service", configvault.EnvMasterKey)
	} else if err := configvault.SaveFile(source, next, true); err != nil {
		return fmt.Errorf("persist rotated master key: %w", err)
	}
	return recordConfigMarker(database, "config_encryption_v1:"+next.ID(), map[string]string{
		"action": configRotateAction, "key_id": current.ID(), "new_key_id": next.ID(),
	})
}

// rewriteAllConfigValues walks both stores and writes every value back through
// the installed codec. Values listed through the stores are plaintext (the
// codec decrypts sealed rows), so writes seal or pass through depending on the
// codec's write flag.
func rewriteAllConfigValues(database db.Database, store db.ServerSettingsStore, report *configEncryptionReport, dry bool) error {
	configs, err := database.ListConfigByPrefix("")
	if err != nil {
		return fmt.Errorf("list server_config: %w", err)
	}
	for _, entry := range configs {
		if db.ConfigValueExempt(entry.Key) || entry.Value == "" {
			report.Skipped++
			continue
		}
		if !dry {
			if err := database.SetConfig(entry.Key, entry.Value); err != nil {
				return fmt.Errorf("write server_config/%s: %w", entry.Key, err)
			}
		}
		report.Values++
	}
	settings, err := store.ListServerSettings("")
	if err != nil {
		return fmt.Errorf("list server_settings: %w", err)
	}
	for k, v := range settings {
		if db.ConfigValueExempt(k) || v == "" {
			report.Skipped++
			continue
		}
		if !dry {
			if err := store.SetServerSetting(k, v); err != nil {
				return fmt.Errorf("write server_settings/%s: %w", k, err)
			}
		}
		report.Values++
	}
	return nil
}

func recordConfigMarker(database db.Database, name string, fields map[string]string) error {
	marker, ok := database.(db.MigrationMarkerRecorder)
	if !ok {
		return errors.New("this database engine has no migration ledger")
	}
	details, _ := json.Marshal(fields)
	if err := marker.RecordMigrationMarker(name, string(details)); err != nil {
		return fmt.Errorf("record migration marker: %w", err)
	}
	return nil
}

// backupConfigDatabase snapshots SQLite into dir before the rewrite. PostgreSQL
// backups belong to the installer (pg_dump); the report says so.
func backupConfigDatabase(database db.Database, dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", nil
	}
	snapshotter, ok := database.(interface {
		SnapshotTo(context.Context, string) error
	})
	if !ok {
		return "not-applicable: use pg_dump for PostgreSQL", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create backup directory: %w", err)
	}
	path := filepath.Join(dir, "config-encryption-"+time.Now().UTC().Format("20060102T150405.000000000Z")+".sqlite3")
	if _, err := os.Stat(path); err == nil {
		return "", fmt.Errorf("backup %s already exists; refusing to overwrite", path)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := snapshotter.SnapshotTo(ctx, path); err != nil {
		return "", fmt.Errorf("snapshot database: %w", err)
	}
	return path, nil
}

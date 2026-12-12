package db

// ServerSettingsStore is the optional key-value store for console-owned
// settings (SMTP credentials, panel policy). It lives in the main database so
// settings survive restarts without extra files; engines that do not implement
// it hide the dependent settings tabs.
type ServerSettingsStore interface {
	GetServerSetting(key string) (string, error)
	SetServerSetting(key, value string) error
	DeleteServerSetting(key string) error
	ListServerSettings(prefix string) (map[string]string, error)
}

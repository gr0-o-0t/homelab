package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/99designs/keyring"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/groot/homelab/internal/config"
	"github.com/groot/homelab/internal/secrets"
)

// ── helpers ───────────────────────────────────────────────────────────────────

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

// erroringKeyring is a keyring.Keyring that always fails, for exercising
// BuildEnv/injectDBEnv's handling of a genuine backend failure (as opposed
// to "secret not set", which Manager.Get reports as a nil error).
type erroringKeyring struct{}

func (erroringKeyring) Get(string) (keyring.Item, error) {
	return keyring.Item{}, errors.New("backend unavailable")
}
func (erroringKeyring) GetMetadata(string) (keyring.Metadata, error) {
	return keyring.Metadata{}, errors.New("backend unavailable")
}
func (erroringKeyring) Set(keyring.Item) error  { return errors.New("backend unavailable") }
func (erroringKeyring) Remove(string) error     { return errors.New("backend unavailable") }
func (erroringKeyring) Keys() ([]string, error) { return nil, errors.New("backend unavailable") }

func erroringSecretsManager() *secrets.Manager {
	return secrets.NewForTest(erroringKeyring{})
}

// ── Load ──────────────────────────────────────────────────────────────────────

func TestLoad_ValidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
vars:
  DOMAIN:
    value: example.com
    required: true
  HOME_SUBDOMAIN:
    value: home
    required: true
secrets:
  TS_AUTHKEY:
    required: true
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "example.com", cfg.Vars["DOMAIN"].Value)
	assert.True(t, cfg.Vars["DOMAIN"].Required)
	assert.Equal(t, "home", cfg.Vars["HOME_SUBDOMAIN"].Value)
	assert.True(t, cfg.Secrets["TS_AUTHKEY"].Required)
}

func TestLoad_Missing(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	assert.NoError(t, err)
	assert.Nil(t, cfg, "missing file should return nil, not error")
}

func TestLoad_InvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", ":\t:bad yaml{{")
	_, err := config.Load(path)
	assert.Error(t, err)
}

func TestServiceConfig_PlacementAndCache(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `
placement:
  ml: worker
  db: core
  web: any
cache_volumes: [model-cache]
`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ml": "worker", "db": "core", "web": "any"}, cfg.Placement)
	assert.Equal(t, []string{"model-cache"}, cfg.CacheVolumes)
}

func TestServiceConfig_PlacementRejectsUnknown(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", "placement: {x: gpu}\n")
	_, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gpu")
}

// ── Save ──────────────────────────────────────────────────────────────────────

func TestSave_Roundtrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := &config.Config{
		Vars: map[string]config.VarEntry{
			"DOMAIN":         {Value: "roundtrip.io", Required: true},
			"HOME_SUBDOMAIN": {Value: "lab", Required: true},
		},
		Secrets: map[string]config.SecretEntry{
			"TS_AUTHKEY": {Required: true},
		},
	}

	require.NoError(t, config.Save(path, original))

	loaded, err := config.Load(path)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, original.Vars["DOMAIN"].Value, loaded.Vars["DOMAIN"].Value)
	assert.Equal(t, original.Vars["DOMAIN"].Required, loaded.Vars["DOMAIN"].Required)
	assert.True(t, loaded.Secrets["TS_AUTHKEY"].Required)
}

func TestSave_Roundtrip_WithGroups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := &config.Config{
		Vars: map[string]config.VarEntry{
			"DOMAIN": {Value: "example.io", Required: true},
		},
		Groups: map[string][]string{
			"media": {"jellyfin", "immich"},
			"utils": {"vaultwarden"},
		},
	}

	require.NoError(t, config.Save(path, original))

	loaded, err := config.Load(path)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, original.Groups, loaded.Groups)
	assert.Equal(t, []string{"jellyfin", "immich"}, loaded.Groups["media"])
	assert.Equal(t, []string{"vaultwarden"}, loaded.Groups["utils"])
}

func TestSave_CreatesParentDirs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deep", "nested", "config.yaml")
	cfg := &config.Config{Vars: map[string]config.VarEntry{"X": {Value: "1"}}}
	require.NoError(t, config.Save(path, cfg))
	_, err := os.Stat(path)
	assert.NoError(t, err)
}

// ── RootConfigFile / ServiceConfigFile ────────────────────────────────────────

func TestRootConfigFile_DefaultsToConfigDir(t *testing.T) {
	result := config.RootConfigFile("/home/user/.config/homelab", "")
	assert.Equal(t, "/home/user/.config/homelab/config.yaml", result)
}

func TestRootConfigFile_FlagOverrides(t *testing.T) {
	result := config.RootConfigFile("/home/user/.config/homelab", "/custom/path/config.yaml")
	assert.Equal(t, "/custom/path/config.yaml", result)
}

func TestServiceConfigFile(t *testing.T) {
	result := config.ServiceConfigFile("/home/user/.config/homelab", "uptime-kuma")
	assert.Equal(t, "/home/user/.config/homelab/services/uptime-kuma/config.yaml", result)
}

// ── BuildEnv ──────────────────────────────────────────────────────────────────

func TestBuildEnv_RootVars(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
vars:
  DOMAIN:
    value: example.com
    required: true
  ACME_EMAIL:
    value: admin@example.com
    required: true
`)
	env, err := config.BuildEnv(cfgPath, dir, "", nil)
	require.NoError(t, err)
	assert.Equal(t, "example.com", env["DOMAIN"])
	assert.Equal(t, "admin@example.com", env["ACME_EMAIL"])
}

func TestBuildEnv_MissingRootConfig(t *testing.T) {
	dir := t.TempDir()
	env, err := config.BuildEnv(filepath.Join(dir, "config.yaml"), dir, "", nil)
	require.NoError(t, err)
	assert.NotNil(t, env)
}

func TestBuildEnv_ServiceVarsOverrideRoot(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
vars:
  DOMAIN:
    value: root.com
    required: true
  HOME_SUBDOMAIN:
    value: home
    required: true
`)
	writeFile(t, dir, "services/myapp/config.yaml", `
vars:
  DOMAIN:
    value: service-override.com
    required: false
  APP_PORT:
    value: "8080"
    required: false
`)
	env, err := config.BuildEnv(cfgPath, dir, "myapp", nil)
	require.NoError(t, err)
	assert.Equal(t, "service-override.com", env["DOMAIN"], "service var should override root")
	assert.Equal(t, "home", env["HOME_SUBDOMAIN"], "root var not overridden by service should remain")
	assert.Equal(t, "8080", env["APP_PORT"], "service-only var should be present")
}

func TestBuildEnv_EmptyVarValueSkipped(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
vars:
  DOMAIN:
    value: ""
    required: true
  ACME_EMAIL:
    value: set@example.com
    required: true
`)
	env, err := config.BuildEnv(cfgPath, dir, "", nil)
	require.NoError(t, err)
	_, hasDomain := env["DOMAIN"]
	assert.False(t, hasDomain, "empty value should not be injected into env")
	assert.Equal(t, "set@example.com", env["ACME_EMAIL"])
}

func TestBuildEnv_NoServiceConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
vars:
  DOMAIN:
    value: base.com
    required: true
`)
	env, err := config.BuildEnv(cfgPath, dir, "nonexistent-service", nil)
	require.NoError(t, err)
	assert.Equal(t, "base.com", env["DOMAIN"], "root vars still present when service config is missing")
}

// ── DefaultConfigDir ──────────────────────────────────────────────────────────

func TestDefaultConfigDir_XDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/custom/xdg")
	result := config.DefaultConfigDir()
	assert.Equal(t, "/custom/xdg/homelab", result)
}

func TestDefaultConfigDir_HomeDir(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	result := config.DefaultConfigDir()
	home, _ := os.UserHomeDir()
	assert.Equal(t, filepath.Join(home, ".config", "homelab"), result)
}

// ── PortEntries ────────────────────────────────────────────────────────────

func TestPortEntries_OldFormat(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `
ports:
  web:
    port: 8080
    protocol: tcp
`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.NotNil(t, cfg.Ports)
	assert.Equal(t, 8080, cfg.Ports["web"].Port)
	assert.Equal(t, "tcp", cfg.Ports["web"].Protocol)
}

// A non-numeric token left of the colon names a subdomain, which replaces the
// service name in the site address — it does not prefix it, and it is not just
// a label for the default port.
func TestPortEntries_NewFormat_Subdomain(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `ports:
  - vault:80
`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.NotNil(t, cfg.Ports)
	assert.Equal(t, 80, cfg.Ports["vault"].Port)
	assert.Equal(t, "vault", cfg.Ports["vault"].Subdomain)
	assert.Zero(t, cfg.Ports["vault"].Listen, "no explicit listen port was given")
}

func TestPortEntries_NewFormat_Unnamed(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `ports:
  - 8080
`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.NotNil(t, cfg.Ports)
	assert.Equal(t, 8080, cfg.Ports["default"].Port)
}

func TestPortEntries_NewFormat_Mapped(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `ports:
  - 8080:9090
`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.NotNil(t, cfg.Ports)
	// Mapped port stored under host port as key, container port as value
	assert.Equal(t, 9090, cfg.Ports["8080"].Port)
}

func TestPortEntries_NewFormat_Multiple(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `ports:
  - web:8080
  - ssh:22
  - 3000
`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.NotNil(t, cfg.Ports)
	assert.Equal(t, 8080, cfg.Ports["web"].Port)
	assert.Equal(t, 22, cfg.Ports["ssh"].Port)
	assert.Equal(t, 3000, cfg.Ports["default"].Port)
}

func TestPortEntries_EmptyList(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `ports:`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Nil(t, cfg.Ports)
}

func TestPortEntries_SaveRoundtrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := &config.Config{
		Ports: config.PortEntries{
			"web": {Port: 8080, Protocol: "tcp"},
			"ssh": {Port: 22, Protocol: "tcp"},
		},
	}
	require.NoError(t, config.Save(path, original))
	loaded, err := config.Load(path)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, original.Ports["web"], loaded.Ports["web"])
	assert.Equal(t, original.Ports["ssh"], loaded.Ports["ssh"])
}

func TestPortEntries_DuplicateDefault(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `ports:
  - 3000
  - 4000
`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	assert.ErrorContains(t, err, `"default" is declared twice`)
	assert.Nil(t, cfg)
}

func TestPortEntries_DefaultPlusMapped(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `ports:
  - 3000
  - 22:22
`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.NotNil(t, cfg.Ports)
	assert.Equal(t, 3000, cfg.Ports["default"].Port)
	assert.Equal(t, 22, cfg.Ports["22"].Port)
}

func TestResolveExtension_Aliases(t *testing.T) {
	assert.Equal(t, "ygg", config.ResolveExtension("yggdrasil"))
	assert.Equal(t, "i2p", config.ResolveExtension("i2pd"))
	assert.Equal(t, "tor", config.ResolveExtension("tor"))
}

// ── DSN templating: single-pass replace ──────────────────────────────────────

func TestBuildEnv_DSNPlaceholderCollision_SinglePassReplace(t *testing.T) {
	// A user/database value that happens to contain another placeholder's
	// literal token used to get corrupted by sequential strings.ReplaceAll
	// calls re-scanning already-substituted text.
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
databases:
  postgres:
    host: dbhost
    port: 5432
`)
	writeFile(t, dir, "services/myapp/config.yaml", `
databases:
  - postgres:
      database: mydb
      user: "{database}"
      env:
        dsn: DATABASE_URL
`)
	env, err := config.BuildEnv(rootPath, dir, "myapp", nil)
	require.NoError(t, err)
	assert.Equal(t, "postgres://{database}:@dbhost:5432/mydb", env["DATABASE_URL"],
		"the {user} substitution's literal value must not be re-matched by the later {database} substitution")
}

// ── databases: malformed entries fail loudly ─────────────────────────────────

// The root `databases:` section is optional and `homelab setup` never writes
// one, so this is the shape a real install has. Every other DB test here
// supplies a root section, which is why a nil rootDB silently skipping
// injection went unnoticed: services came up with an empty DATABASE_URL.
func TestBuildEnv_DBInjection_WithoutRootDatabasesSection(t *testing.T) {
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
vars:
  DOMAIN:
    value: example.com
`)
	writeFile(t, dir, "services/myapp/config.yaml", `
databases:
  - postgres:
      database: mydb
      user: myuser
      env:
        dsn: DATABASE_URL
        host: DB_HOST
        port: DB_PORT
  - redis:
      env:
        host: REDIS_HOST
        port: REDIS_PORT
`)
	env, err := config.BuildEnv(rootPath, dir, "myapp", nil)
	require.NoError(t, err)

	assert.Equal(t, "homelab-postgres", env["DB_HOST"], "should default to the shared postgres container")
	assert.Equal(t, "5432", env["DB_PORT"])
	assert.Equal(t, "postgres://myuser:@homelab-postgres:5432/mydb", env["DATABASE_URL"])
	assert.Equal(t, "homelab-redis", env["REDIS_HOST"], "should default to the shared redis container")
	assert.Equal(t, "6379", env["REDIS_PORT"])
}

// A root section that names one engine must not suppress the others.
func TestBuildEnv_DBInjection_PartialRootDatabasesSection(t *testing.T) {
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
databases:
  postgres:
    host: my-pg
`)
	writeFile(t, dir, "services/myapp/config.yaml", `
databases:
  - postgres:
      env:
        host: DB_HOST
        port: DB_PORT
  - redis:
      env:
        host: REDIS_HOST
`)
	env, err := config.BuildEnv(rootPath, dir, "myapp", nil)
	require.NoError(t, err)

	assert.Equal(t, "my-pg", env["DB_HOST"], "explicit root override wins")
	assert.Equal(t, "5432", env["DB_PORT"], "a root host without a port still gets the engine default")
	assert.Equal(t, "homelab-redis", env["REDIS_HOST"], "an undeclared engine still falls back to its shared container")
}

func TestServiceDatabases_MalformedEntry_Errors(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.yaml", `databases:
  - postgres
  - redis:
      env:
        host: REDIS_HOST
`)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	require.NotNil(t, cfg)

	_, err = cfg.ServiceDatabases()
	assert.ErrorContains(t, err, "databases:",
		"a malformed entry (bare scalar instead of a type/options mapping) must not be silently dropped")
}

// ── Genuine keyring errors are surfaced, not swallowed as "not set" ──────────

func TestBuildEnv_PropagatesGenuineKeyringError_RootSecret(t *testing.T) {
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
secrets:
  TS_AUTHKEY:
    required: true
`)
	env, err := config.BuildEnv(rootPath, dir, "", erroringSecretsManager())
	assert.Error(t, err, "a genuine keyring backend failure must not be silently swallowed")
	_, present := env["TS_AUTHKEY"]
	assert.False(t, present, "a secret whose lookup failed should not appear in env as empty")
}

func TestBuildEnv_PropagatesGenuineKeyringError_ServiceSecret(t *testing.T) {
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", "vars:\n  DOMAIN:\n    value: example.com\n")
	writeFile(t, dir, "services/myapp/config.yaml", `
secrets:
  API_KEY:
    required: true
`)
	_, err := config.BuildEnv(rootPath, dir, "myapp", erroringSecretsManager())
	assert.Error(t, err)
}

func TestBuildEnv_PropagatesGenuineKeyringError_DBPassword(t *testing.T) {
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", `
databases:
  postgres:
    host: dbhost
    port: 5432
`)
	writeFile(t, dir, "services/myapp/config.yaml", `
databases:
  - postgres:
      database: mydb
      user: myuser
      env:
        dsn: DATABASE_URL
`)
	_, err := config.BuildEnv(rootPath, dir, "myapp", erroringSecretsManager())
	assert.Error(t, err)
}

// ── port grammar ──────────────────────────────────────────────────────────────

func TestParsePortString_Grammar(t *testing.T) {
	for _, tc := range []struct {
		spec   string
		key    string
		port   int
		listen int
		sub    string
		protos []string
	}{
		{"8080", "default", 8080, 0, "", []string{"tcp", "udp"}},
		{"80:8080", "80", 8080, 80, "", []string{"tcp", "udp"}},
		{"vault:80", "vault", 80, 0, "vault", []string{"tcp", "udp"}},
		{"22:22/tcp", "22", 22, 22, "", []string{"tcp"}},
		{"53:53/udp", "53", 53, 53, "", []string{"udp"}},
		{"8080/tcp/udp", "default", 8080, 0, "", []string{"tcp", "udp"}},
	} {
		key, entry, err := config.ParsePortString(tc.spec)
		require.NoError(t, err, tc.spec)
		assert.Equal(t, tc.key, key, tc.spec)
		assert.Equal(t, tc.port, entry.Port, tc.spec)
		assert.Equal(t, tc.listen, entry.Listen, tc.spec)
		assert.Equal(t, tc.sub, entry.Subdomain, tc.spec)
		assert.Equal(t, tc.protos, entry.Protocols, tc.spec)
	}
}

// Unspecified means both protocols, and only the TCP half is routable by Caddy.
func TestPortEntry_HasTCP(t *testing.T) {
	_, both, _ := config.ParsePortString("8080")
	assert.True(t, both.HasTCP())

	_, udpOnly, _ := config.ParsePortString("53:53/udp")
	assert.False(t, udpOnly.HasTCP(), "a udp-only port has nothing for Caddy to serve")

	_, tcpOnly, _ := config.ParsePortString("22:22/tcp")
	assert.True(t, tcpOnly.HasTCP())
}

func TestParsePortString_Rejects(t *testing.T) {
	for _, spec := range []string{"", "a:b:c", "vault:", ":80", "0", "70000", "80:8080/sctp"} {
		_, _, err := config.ParsePortString(spec)
		assert.Error(t, err, spec)
	}
}

// ── shared redis / garage injection ──────────────────────────────────────────

func memSecrets(t *testing.T, kv map[[2]string]string) *secrets.Manager {
	t.Helper()
	sm := secrets.NewForTest(keyring.NewArrayKeyring(nil))
	for k, v := range kv {
		require.NoError(t, sm.Set(k[0], k[1], v))
	}
	return sm
}

func TestBuildEnv_RedisPasswordAndDBNumber(t *testing.T) {
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "services/netbox/config.yaml", `
databases:
  - redis:
      name: tasks
      env:
        host: REDIS_HOST
        password: REDIS_PASSWORD
        db: REDIS_DB_TASK
        dsn: TASK_URL
  - redis:
      name: cache
      env:
        db: REDIS_DB_CACHE
`)
	_, _, err := config.AllocateRedisDB(dir, "other", "", 1)
	require.NoError(t, err)
	tasks, _, err := config.AllocateRedisDB(dir, "netbox", "tasks", 1)
	require.NoError(t, err)
	cache, _, err := config.AllocateRedisDB(dir, "netbox", "cache", 1)
	require.NoError(t, err)
	require.Equal(t, []int{2, 3}, []int{tasks, cache})

	sm := memSecrets(t, map[[2]string]string{
		{"redis", config.RedisPasswordKey}:   "sharedpw",
		{"", config.DBPasswordKey("netbox")}: "not-for-redis",
	})
	env, err := config.BuildEnv(rootPath, dir, "netbox", sm)
	require.NoError(t, err)

	assert.Equal(t, "homelab-redis", env["REDIS_HOST"])
	assert.Equal(t, "sharedpw", env["REDIS_PASSWORD"], "redis gets the shared password, not the service's SQL password")
	assert.Equal(t, "2", env["REDIS_DB_TASK"])
	assert.Equal(t, "3", env["REDIS_DB_CACHE"])
	assert.Equal(t, "redis://:sharedpw@homelab-redis:6379/2", env["TASK_URL"])
}

// Before the provisioner has allocated a number, guessing one would put the
// service in a database another service owns.
func TestBuildEnv_RedisUnallocated_InjectsNoDB(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "services/searxng/config.yaml", `
databases:
  - redis:
      env:
        db: REDIS_DB
        dsn: REDIS_URL
        host: REDIS_HOST
`)
	env, err := config.BuildEnv(filepath.Join(dir, "config.yaml"), dir, "searxng", nil)
	require.NoError(t, err)
	assert.NotContains(t, env, "REDIS_DB")
	assert.NotContains(t, env, "REDIS_URL")
	assert.Equal(t, "homelab-redis", env["REDIS_HOST"])
}

func TestBuildEnv_S3Keys(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "services/appflowy/config.yaml", `
databases:
  - s3:
      env:
        endpoint: S3_URL
        region: S3_REGION
        bucket: S3_BUCKET
        access_key: S3_ACCESS
        secret_key: S3_SECRET
        password: SHOULD_BE_EMPTY
`)
	sm := memSecrets(t, map[[2]string]string{
		{"appflowy", config.GarageAccessKeyIDKey}: "GKabc",
		{"appflowy", config.GarageSecretKeyKey}:   "sekrit",
		{"", config.DBPasswordKey("appflowy")}:    "sqlpw",
	})
	env, err := config.BuildEnv(filepath.Join(dir, "config.yaml"), dir, "appflowy", sm)
	require.NoError(t, err)
	assert.Equal(t, "http://homelab-garage:3900", env["S3_URL"])
	assert.Equal(t, "garage", env["S3_REGION"])
	assert.Equal(t, "appflowy", env["S3_BUCKET"], "bucket defaults to the service name")
	assert.Equal(t, "GKabc", env["S3_ACCESS"])
	assert.Equal(t, "sekrit", env["S3_SECRET"])
	assert.Equal(t, "", env["SHOULD_BE_EMPTY"], "the SQL password must never reach an s3 mapping")
}

func TestBuildEnv_AMQPVhostAndUser(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "services/celery/config.yaml", `
databases:
  - amqp:
      env:
        host: MQ_HOST
        port: MQ_PORT
        user: MQ_USER
        password: MQ_PASSWORD
        vhost: MQ_VHOST
        dsn: BROKER_URL
`)
	sm := memSecrets(t, map[[2]string]string{
		{"celery", config.AMQPPasswordKey}:   "mqpw",
		{"", config.DBPasswordKey("celery")}: "sqlpw",
	})
	env, err := config.BuildEnv(filepath.Join(dir, "config.yaml"), dir, "celery", sm)
	require.NoError(t, err)
	assert.Equal(t, "homelab-rabbitmq", env["MQ_HOST"])
	assert.Equal(t, "5672", env["MQ_PORT"])
	assert.Equal(t, "celery", env["MQ_USER"], "user defaults to the service name")
	assert.Equal(t, "mqpw", env["MQ_PASSWORD"], "the amqp password, not the SQL one")
	assert.Equal(t, "celery", env["MQ_VHOST"], "vhost defaults to the service name")
	assert.Equal(t, "amqp://celery:mqpw@homelab-rabbitmq:5672/celery", env["BROKER_URL"])
}

func TestSecretEntry_GenerateRoundTrips(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, dir, "config.yaml", "secrets:\n  REDIS_PASSWORD:\n    required: true\n    generate: password\n")
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.NoError(t, config.Save(path, cfg))
	cfg, err = config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, "password", cfg.Secrets["REDIS_PASSWORD"].Generate, "setup rewrites config.yaml; generate: must survive")
}

// ── read-only access to another service's database ───────────────────────────

const grafanaReadOnlyDecl = `
databases:
  - postgres:
      database: taash
      user: taash_ro
      readonly: true
      env:
        host: TAASH_PG_HOST
        port: TAASH_PG_PORT
        user: TAASH_RO_USER
        password: TAASH_RO_PASSWORD
        database: TAASH_PG_DB
`

func TestServiceConfig_ReadOnlyValidation(t *testing.T) {
	cases := []struct {
		name, decl, field string
	}{
		{"not postgres", "  - mariadb:\n      database: taash\n      user: ro\n      readonly: true\n", "readonly"},
		{"no database", "  - postgres:\n      user: ro\n      readonly: true\n", "database"},
		{"no user", "  - postgres:\n      database: taash\n      readonly: true\n", "user"},
		{"superuser", "  - postgres:\n      database: taash\n      user: ro\n      readonly: true\n      superuser: true\n", "superuser"},
		{"extensions", "  - postgres:\n      database: taash\n      user: ro\n      readonly: true\n      extensions: [pgcrypto]\n", "extensions"},
		{"duplicate user", "  - postgres:\n      database: taash\n      user: ro\n      readonly: true\n  - postgres:\n      database: other\n      user: ro\n      readonly: true\n", "user \"ro\" is declared twice"},
		{"reserved pg_ user", "  - postgres:\n      database: taash\n      user: pg_read_all_data\n      readonly: true\n", "pg_"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "services/grafana/config.yaml", "databases:\n"+tc.decl)
			_, err := config.Load(config.ServiceConfigFile(dir, "grafana"))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "grafana")
			assert.Contains(t, err.Error(), tc.field)
		})
	}

	dir := t.TempDir()
	writeFile(t, dir, "services/grafana/config.yaml", grafanaReadOnlyDecl)
	cfg, err := config.Load(config.ServiceConfigFile(dir, "grafana"))
	require.NoError(t, err)
	dbs, err := cfg.ServiceDatabases()
	require.NoError(t, err)
	require.Len(t, dbs, 1)
	assert.True(t, dbs[0].ReadOnly)
}

// The read-only role's password is the consumer's own generated database
// password, injected like any other declaration's.
func TestBuildEnv_ReadOnlyInjects(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "services/grafana/config.yaml", grafanaReadOnlyDecl)
	sm := memSecrets(t, map[[2]string]string{
		{"", config.DBPasswordKey("grafana")}: "ropw",
	})
	env, keys, err := config.BuildEnvWithSecrets(filepath.Join(dir, "config.yaml"), dir, "grafana", sm)
	require.NoError(t, err)
	assert.Equal(t, "ropw", env["TAASH_RO_PASSWORD"])
	assert.Contains(t, keys, "TAASH_RO_PASSWORD")
	assert.Equal(t, "taash_ro", env["TAASH_RO_USER"])
	assert.Equal(t, "taash", env["TAASH_PG_DB"])
	assert.Equal(t, "homelab-postgres", env["TAASH_PG_HOST"])
	assert.Equal(t, "5432", env["TAASH_PG_PORT"])
	assert.NotContains(t, keys, "TAASH_RO_USER")
}

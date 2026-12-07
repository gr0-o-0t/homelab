package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/groot/homelab/internal/fsutil"
)

// Shared-service credentials and state that are not per-database passwords.
//
// Every dependency a service declares under `databases:` is served by one
// shared instance — postgres, mariadb, redis, garage, rabbitmq — and isolated
// inside it: a database and role per service on the SQL engines, a database
// number per service on redis, a bucket and access key per service on garage,
// a vhost and user per service on rabbitmq.

const (
	// RedisPasswordKey is the shared redis password, stored in the keyring
	// under the redis service's own namespace. Every consumer authenticates
	// with it; isolation between them is the per-service database number.
	RedisPasswordKey = "REDIS_PASSWORD"

	// RedisDBCount is the `--databases` value the shared redis runs with. The
	// allocator hands out 1..RedisDBCount-1: database 0 is what a client that
	// cannot select a database falls back to, so it is never given to anyone.
	RedisDBCount = 64

	// GarageAccessKeyIDKey and GarageSecretKeyKey hold a service's Garage
	// access key, in that service's keyring namespace.
	GarageAccessKeyIDKey = "GARAGE_ACCESS_KEY_ID"
	GarageSecretKeyKey   = "GARAGE_SECRET_ACCESS_KEY"

	// S3Region is the region the shared Garage answers for (garage.toml
	// s3_region). Garage rejects a SigV4 scope naming any other region.
	S3Region = "garage"

	// AMQPPasswordKey holds a service's RabbitMQ password, in that service's
	// keyring namespace. Its user and vhost are both the service name.
	AMQPPasswordKey = "AMQP_PASSWORD"

	// RabbitMQAdminUser is the shared RabbitMQ's administrator (the
	// management UI login); no service may be provisioned under that name.
	RabbitMQAdminUser = "admin"

	// redisDBFile records which service owns which redis database number.
	redisDBFile = "redis-dbs.yaml"
)

// RedisDBKey names one redis allocation: the service, plus the declaration's
// instance name when a service holds more than one database.
func RedisDBKey(svc, name string) string {
	if name == "" {
		return svc
	}
	return svc + "/" + name
}

// RedisDBFile returns the path of the redis allocation table.
func RedisDBFile(configDir string) string {
	return filepath.Join(configDir, redisDBFile)
}

// LoadRedisDBs reads the allocation table. A missing file is an empty table.
func LoadRedisDBs(configDir string) (map[string]int, error) {
	data, err := os.ReadFile(RedisDBFile(configDir)) // #nosec G304 -- config dir path
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]int{}, nil
		}
		return nil, fmt.Errorf("reading redis allocations: %w", err)
	}
	m := map[string]int{}
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", RedisDBFile(configDir), err)
	}
	return m, nil
}

func saveRedisDBs(configDir string, m map[string]int) error {
	data, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	header := "# Managed by homelab: the shared redis database number each service owns.\n" +
		"# A number stays reserved until its service is deleted. Do not hand-edit\n" +
		"# while services are running.\n"
	if err := fsutil.WriteFile(RedisDBFile(configDir), append([]byte(header), data...)); err != nil {
		return fmt.Errorf("writing redis allocations: %w", err)
	}
	return nil
}

// AllocateRedisDB returns the first database number owned by (svc, name),
// assigning the lowest free block of span consecutive numbers on first use
// (span < 1 counts as 1). The numbers after the first are recorded as
// `<key>+1`, `<key>+2`, … so the table stays one number per entry. fresh
// reports a new or changed assignment, so the caller can clear whatever a
// previous owner of those numbers left behind.
//
// An existing allocation is kept when its block is still free of other
// owners (a span that grew claims the numbers above it); otherwise the whole
// block moves.
//
// When no block is free, entries whose service directory no longer exists
// (deleted by hand, or by a homelab that predates release-on-delete) are
// reclaimed before giving up — a number is never taken from an installed
// service.
func AllocateRedisDB(configDir, svc, name string, span int) (n int, fresh bool, err error) {
	if span < 1 {
		span = 1
	}
	m, err := LoadRedisDBs(configDir)
	if err != nil {
		return 0, false, err
	}
	key := RedisDBKey(svc, name)
	if base, ok := m[key]; ok {
		if ownsRedisBlock(m, key, base, span) {
			return base, false, nil
		}
		deleteRedisBlock(m, key)
		if n = base; !redisBlockFree(m, n, span) {
			n = 0
		}
	}

	if n == 0 {
		n = lowestFreeRedisBlock(m, span)
	}
	if n == 0 {
		var stale []string
		for k := range m {
			owner, _, _ := strings.Cut(k, "/")
			owner, _, _ = strings.Cut(owner, "+")
			if _, err := os.Stat(filepath.Join(configDir, "services", owner)); os.IsNotExist(err) {
				stale = append(stale, k)
			}
		}
		for _, k := range stale {
			delete(m, k)
		}
		n = lowestFreeRedisBlock(m, span)
	}
	if n == 0 {
		return 0, false, fmt.Errorf("no %d free consecutive shared redis databases (of %d; see %s)",
			span, RedisDBCount-1, RedisDBFile(configDir))
	}
	m[key] = n
	for i := 1; i < span; i++ {
		m[fmt.Sprintf("%s+%d", key, i)] = n + i
	}
	if err := saveRedisDBs(configDir, m); err != nil {
		return 0, false, err
	}
	return n, true, nil
}

// isRedisBlockKey reports whether k is key itself or one of its `+i` entries.
func isRedisBlockKey(k, key string) bool {
	return k == key || strings.HasPrefix(k, key+"+")
}

// ownsRedisBlock reports whether key's entries are exactly base..base+span-1.
func ownsRedisBlock(m map[string]int, key string, base, span int) bool {
	owned := 0
	for k := range m {
		if isRedisBlockKey(k, key) {
			owned++
		}
	}
	if owned != span {
		return false
	}
	for i := 1; i < span; i++ {
		if m[fmt.Sprintf("%s+%d", key, i)] != base+i {
			return false
		}
	}
	return true
}

func deleteRedisBlock(m map[string]int, key string) {
	for k := range m {
		if isRedisBlockKey(k, key) {
			delete(m, k)
		}
	}
}

func redisBlockFree(m map[string]int, base, span int) bool {
	if base < 1 || base+span > RedisDBCount {
		return false
	}
	for _, used := range m {
		if used >= base && used < base+span {
			return false
		}
	}
	return true
}

func lowestFreeRedisBlock(m map[string]int, span int) int {
	for n := 1; n+span <= RedisDBCount; n++ {
		if redisBlockFree(m, n, span) {
			return n
		}
	}
	return 0
}

// ReleaseRedisDB frees every number held by (svc, name). Releasing an
// unallocated key is a no-op.
func ReleaseRedisDB(configDir, svc, name string) error {
	m, err := LoadRedisDBs(configDir)
	if err != nil {
		return err
	}
	key := RedisDBKey(svc, name)
	if _, ok := m[key]; !ok {
		return nil
	}
	deleteRedisBlock(m, key)
	return saveRedisDBs(configDir, m)
}

// serviceNameRE is what a service name may look like. Names become path
// segments, Caddy site addresses and compose project names, so anything else
// ("../core", "*", a space) is refused before it reaches any of them.
var serviceNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ReservedServiceName is the leader agent's own stack (the homelab_agent
// Swarm service): no service may take it.
const ReservedServiceName = "agent"

// ValidServiceName reports whether name is a legal service name.
func ValidServiceName(name string) error {
	if !serviceNameRE.MatchString(name) {
		return fmt.Errorf("invalid service name %q: use lowercase letters, digits, '-' and '_'", name)
	}
	if name == ReservedServiceName {
		return fmt.Errorf("service name %q is reserved for the homelab agent", name)
	}
	return nil
}

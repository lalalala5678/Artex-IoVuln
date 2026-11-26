package server

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/Autumn-27/artex/db"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// llmEnvironmentVariables are the variables the engine reads to configure a model
// provider (agent.FromEnv) plus the OpenAI SDK default endpoint.
var llmEnvironmentVariables = []string{
	"ARTEX_LLM_PROVIDER", "ARTEX_LLM_MODEL", "ARTEX_LLM_BASE_URL", "ARTEX_LLM_PROXY", "ARTEX_LLM_STREAM",
	"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
	"OPENAI_BASE_URL",
}

// clearLLMEnvironment keeps the suite hermetic. Many tests start a real Manager and
// Server; the engine then picks up whatever model credentials the developer's shell
// exports and sends real requests for every open intent left in the shared test
// database. Tests that need these variables set them with t.Setenv.
func clearLLMEnvironment() {
	for _, name := range llmEnvironmentVariables {
		_ = os.Unsetenv(name)
	}
}

// startTestServer starts a real Server for a test and shuts it down when the test
// ends. A server must never be started on context.Background() in a test: its
// scheduler, archive, decompile and notification goroutines keep running on the
// shared test database after the test and change what later tests are looking at
// (e.g. TestRemarksRoundTripPreservesExecutionState). Cleanup runs last-registered
// first: cancel the context so the goroutines exit, then wait for the proxy-pool one.
func startTestServer(t *testing.T, m *Manager, skillDir, dataDir, baseDir string) *Server {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, skillDir, dataDir, baseDir)
	t.Cleanup(func() { s.Close() })
	t.Cleanup(func() { cancel() })
	return s
}

// TestMain acquires a PostgreSQL advisory lock (7337741002) for the entire
// server test suite so cross-package DELETE cleanup races with db/agent
// packages are avoided when running `go test ./...`.
func TestMain(m *testing.M) {
	clearLLMEnvironment()
	dsn, _, err := db.DSN()
	if err != nil {
		os.Exit(m.Run())
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil || conn.Ping() != nil {
		os.Exit(m.Run())
	}
	defer conn.Close()
	if _, err := conn.Exec(`SELECT pg_advisory_lock(7337741002)`); err != nil {
		os.Exit(m.Run())
	}
	defer conn.Exec(`SELECT pg_advisory_unlock(7337741002)`) //nolint:errcheck
	os.Exit(m.Run())
}

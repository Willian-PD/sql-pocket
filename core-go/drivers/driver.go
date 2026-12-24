package drivers

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// ErrCommitStateAmbiguous is returned when a Commit is interrupted by context cancellation or
// connection failure, leaving the remote database transaction outcome unknown.
var ErrCommitStateAmbiguous = errors.New("commit outcome ambiguous due to cancellation or connection failure; session invalidated")

// SecretString holds sensitive credentials (such as DB passwords).
// It redacts itself when marshaled to JSON or formatted in logs, while still supporting UnmarshalJSON.
type SecretString string

func (s SecretString) Value() string    { return string(s) }
func (s SecretString) String() string   { return "[REDACTED]" }
func (s SecretString) GoString() string { return `"[REDACTED]"` }

func (s SecretString) MarshalJSON() ([]byte, error) {
	return []byte(`"[REDACTED]"`), nil
}

func (s *SecretString) UnmarshalJSON(data []byte) error {
	var plain string
	if err := json.Unmarshal(data, &plain); err != nil {
		return err
	}
	*s = SecretString(plain)
	return nil
}

// Dialect identifies the target database engine.
type Dialect string

const (
	DialectOracle   Dialect = "oracle"
	DialectPostgres Dialect = "postgres"
	DialectMySQL    Dialect = "mysql"
	DialectMSSQL    Dialect = "mssql"
)

// Environment tags a connection for safety guardrails (DEV, HML, PROD).
type Environment string

const (
	EnvDev  Environment = "DEV"
	EnvHML  Environment = "HML"
	EnvProd Environment = "PROD"
)

// ConnectionConfig holds parameters needed to open a database connection.
type ConnectionConfig struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Dialect     Dialect           `json:"dialect"`
	Environment Environment       `json:"environment"`
	Host        string            `json:"host"`
	Port        int               `json:"port"`
	ServiceName string            `json:"serviceName,omitempty"` // Oracle Service Name
	SID         string            `json:"sid,omitempty"`         // Oracle SID (legacy)
	Database    string            `json:"database,omitempty"`    // Postgres / MySQL / MSSQL
	Username    string            `json:"username"`
	Password    SecretString      `json:"password"`
	SSL         bool              `json:"ssl,omitempty"`
	TimeoutSec  int               `json:"timeoutSec,omitempty"`
	Options     map[string]string `json:"options,omitempty"`
}

// ColumnMeta describes a column returned by a query.
type ColumnMeta struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// QueryResult is the standardized result of executing a single SQL statement.
type QueryResult struct {
	Columns             []ColumnMeta `json:"columns,omitempty"`
	Rows                [][]any      `json:"rows,omitempty"`
	RowsAffected        int64        `json:"rowsAffected"`
	HasMore             bool         `json:"hasMore"`
	Page                int          `json:"page"`
	PageSize            int          `json:"pageSize"`
	ElapsedMs           int64        `json:"elapsedMs"`
	DBMSOutput          string       `json:"dbmsOutput,omitempty"`
	DBMSOutputTruncated bool         `json:"dbmsOutputTruncated,omitempty"`
	Message             string       `json:"message,omitempty"`
	IsResultSet         bool         `json:"isResultSet"`
	TxReset             bool         `json:"txReset,omitempty"`
}

// SessionConn represents an open, stateful database connection managed by the SessionManager.
// Transactions are explicit (autoCommit = false by default) so DML never auto-commits unexpectedly.
type SessionConn interface {
	Execute(ctx context.Context, sqlText string, page, pageSize int) (*QueryResult, error)
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
	Ping(ctx context.Context) error
	Close() error
}

// Driver creates connections for a specific database dialect.
type Driver interface {
	Dialect() Dialect
	DDLAutoCommits() bool
	TestConnection(ctx context.Context, cfg ConnectionConfig) (time.Duration, error)
	OpenSession(ctx context.Context, cfg ConnectionConfig) (SessionConn, error)
}

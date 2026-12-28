package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var tenantTxDriverID atomic.Uint64

type tenantTxDriver struct {
	state *tenantTxState
}

type tenantTxState struct {
	mu            sync.Mutex
	nextConnID    int
	beginCount    int
	commitCount   int
	rollbackCount int
	execQueries   []string
	execArgs      [][]driver.NamedValue
	execConnIDs   []int
	execErr       error
	commitErr     error
}

type tenantTxConn struct {
	state  *tenantTxState
	connID int
}

type tenantTx struct {
	state *tenantTxState
}

func (d tenantTxDriver) Open(string) (driver.Conn, error) {
	d.state.mu.Lock()
	defer d.state.mu.Unlock()
	d.state.nextConnID++
	return &tenantTxConn{state: d.state, connID: d.state.nextConnID}, nil
}

func (c *tenantTxConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepared statements are not supported")
}

func (c *tenantTxConn) Close() error {
	return nil
}

func (c *tenantTxConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *tenantTxConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.beginCount++
	return &tenantTx{state: c.state}, nil
}

func (c *tenantTxConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.execQueries = append(c.state.execQueries, query)
	c.state.execArgs = append(c.state.execArgs, append([]driver.NamedValue(nil), args...))
	c.state.execConnIDs = append(c.state.execConnIDs, c.connID)
	if c.state.execErr != nil {
		return nil, c.state.execErr
	}
	return driver.RowsAffected(1), nil
}

func (tx *tenantTx) Commit() error {
	tx.state.mu.Lock()
	defer tx.state.mu.Unlock()
	tx.state.commitCount++
	return tx.state.commitErr
}

func (tx *tenantTx) Rollback() error {
	tx.state.mu.Lock()
	defer tx.state.mu.Unlock()
	tx.state.rollbackCount++
	return nil
}

func openTenantTxDB(t *testing.T, state *tenantTxState) *gorm.DB {
	t.Helper()
	driverName := fmt.Sprintf("tenant-tx-%d", tenantTxDriverID.Add(1))
	sql.Register(driverName, tenantTxDriver{state: state})
	sqlDB, err := sql.Open(driverName, "")
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	db, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: sqlDB}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
	})
	if err != nil {
		t.Fatalf("gorm.Open() error = %v", err)
	}
	return db
}

func TestWithTenantTxSetsLocalContextInCallbackTransaction(t *testing.T) {
	state := &tenantTxState{}
	db := openTenantTxDB(t, state)
	var callbackTx *gorm.DB

	err := WithTenantTx(context.Background(), db, "tenant-a", func(tx *gorm.DB) error {
		callbackTx = tx
		return tx.Exec("SELECT 1").Error
	})
	if err != nil {
		t.Fatalf("WithTenantTx() error = %v", err)
	}
	if callbackTx == nil {
		t.Fatal("transaction callback was not called")
	}
	if state.beginCount != 1 || state.commitCount != 1 || state.rollbackCount != 0 {
		t.Fatalf("transaction counts = begin %d, commit %d, rollback %d", state.beginCount, state.commitCount, state.rollbackCount)
	}
	if len(state.execQueries) != 2 || !strings.Contains(state.execQueries[0], "set_config('app.tenant_id'") {
		t.Fatalf("executed queries = %#v", state.execQueries)
	}
	if len(state.execConnIDs) != 2 || state.execConnIDs[0] != state.execConnIDs[1] {
		t.Fatalf("transaction statements used different connections: %v", state.execConnIDs)
	}
	if len(state.execArgs[0]) != 1 || state.execArgs[0][0].Value != "tenant-a" {
		t.Fatalf("tenant context args = %#v, want parameterized tenant ID", state.execArgs[0])
	}
}

func TestWithTenantTxRollsBackWhenCallbackFails(t *testing.T) {
	state := &tenantTxState{}
	db := openTenantTxDB(t, state)
	wantErr := errors.New("callback failed")

	err := WithTenantTx(context.Background(), db, "tenant-a", func(*gorm.DB) error { return wantErr })
	if !errors.Is(err, wantErr) {
		t.Fatalf("WithTenantTx() error = %v, want %v", err, wantErr)
	}
	if state.commitCount != 0 || state.rollbackCount != 1 {
		t.Fatalf("transaction counts = commit %d, rollback %d", state.commitCount, state.rollbackCount)
	}
}

func TestWithTenantTxDoesNotCallCallbackWhenContextSetupFails(t *testing.T) {
	wantErr := errors.New("database unavailable")
	state := &tenantTxState{execErr: wantErr}
	db := openTenantTxDB(t, state)
	callbackCalled := false

	err := WithTenantTx(context.Background(), db, "tenant-a", func(*gorm.DB) error {
		callbackCalled = true
		return nil
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("WithTenantTx() error = %v, want %v", err, wantErr)
	}
	if callbackCalled || state.commitCount != 0 || state.rollbackCount != 1 {
		t.Fatalf("callback called = %v, commit = %d, rollback = %d", callbackCalled, state.commitCount, state.rollbackCount)
	}
}

func TestWithTenantTxReturnsCommitError(t *testing.T) {
	wantErr := errors.New("commit failed")
	state := &tenantTxState{commitErr: wantErr}
	db := openTenantTxDB(t, state)

	err := WithTenantTx(context.Background(), db, "tenant-a", func(*gorm.DB) error { return nil })
	if !errors.Is(err, wantErr) {
		t.Fatalf("WithTenantTx() error = %v, want %v", err, wantErr)
	}
	if state.commitCount != 1 {
		t.Fatalf("commit count = %d, want 1", state.commitCount)
	}
}

func TestWithTenantTxSetsContextAgainOnReusedConnection(t *testing.T) {
	state := &tenantTxState{}
	db := openTenantTxDB(t, state)
	for _, tenantID := range []string{"tenant-a", "tenant-b"} {
		if err := WithTenantTx(context.Background(), db, tenantID, func(*gorm.DB) error { return nil }); err != nil {
			t.Fatalf("WithTenantTx(%q) error = %v", tenantID, err)
		}
	}
	if state.nextConnID != 1 {
		t.Fatalf("database connections opened = %d, want one reused connection", state.nextConnID)
	}
	if len(state.execQueries) != 2 {
		t.Fatalf("context setup query count = %d, want 2", len(state.execQueries))
	}
	for i, tenantID := range []string{"tenant-a", "tenant-b"} {
		if !strings.Contains(state.execQueries[i], "set_config('app.tenant_id'") || !strings.Contains(state.execQueries[i], ", true)") {
			t.Errorf("context setup query %d = %q, want transaction-local set_config", i, state.execQueries[i])
		}
		if len(state.execArgs[i]) != 1 || state.execArgs[i][0].Value != tenantID {
			t.Errorf("context setup args %d = %#v, want tenant %q", i, state.execArgs[i], tenantID)
		}
	}
}

func TestWithTenantTxRejectsInvalidArgumentsBeforeBeginning(t *testing.T) {
	state := &tenantTxState{}
	db := openTenantTxDB(t, state)
	tests := []struct {
		name     string
		db       *gorm.DB
		tenantID string
		callback func(*gorm.DB) error
	}{
		{name: "nil database", tenantID: "tenant-a", callback: func(*gorm.DB) error { return nil }},
		{name: "blank tenant", db: db, tenantID: " \t", callback: func(*gorm.DB) error { return nil }},
		{name: "nil callback", db: db, tenantID: "tenant-a"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := WithTenantTx(context.Background(), test.db, test.tenantID, test.callback); err == nil {
				t.Fatal("WithTenantTx() error = nil, want validation error")
			}
		})
	}
	if state.beginCount != 0 {
		t.Fatalf("begin count = %d, want 0", state.beginCount)
	}
}

var _ driver.ExecerContext = (*tenantTxConn)(nil)
var _ driver.ConnBeginTx = (*tenantTxConn)(nil)
var _ driver.Tx = (*tenantTx)(nil)

package postgres

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// WithTenantTx runs fn in a transaction configured for the supplied tenant.
// Tenant-owned queries in fn must still include explicit tenant predicates;
// PostgreSQL row-level security is defense in depth.
func WithTenantTx(ctx context.Context, db *gorm.DB, tenantID string, fn func(*gorm.DB) error) error {
	if db == nil {
		return fmt.Errorf("database is required")
	}
	if strings.TrimSpace(tenantID) == "" {
		return fmt.Errorf("tenant ID is required")
	}
	if fn == nil {
		return fmt.Errorf("transaction callback is required")
	}

	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT set_config('app.tenant_id', ?, true)", tenantID).Error; err != nil {
			return fmt.Errorf("set tenant RLS context: %w", err)
		}
		return fn(tx)
	})
}

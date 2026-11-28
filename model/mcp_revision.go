package model

import (
	"context"
	"crypto/hmac"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrMCPRecordChanged = errors.New("record has changed; read its current revision")

type mcpRecordRevisionKey struct{}

// Revisions are opaque snapshots. The MAC prevents a partial projection from
// becoming an oracle for fields that the operator did not receive.
func MCPRecordRevision(value any) (string, error) {
	if err := ValidateMCPAdminCatalogRow(value); err != nil {
		return "", err
	}
	data, err := common.Marshal(value)
	if err != nil {
		return "", err
	}
	return common.GenerateHMAC("lemonhub/mcp/record/v1\x00" + string(data)), nil
}

func WithMCPRecordRevision(ctx context.Context, revision string) context.Context {
	return context.WithValue(ctx, mcpRecordRevisionKey{}, revision)
}

func HasMCPRecordRevision(ctx context.Context) bool {
	_, ok := ctx.Value(mcpRecordRevisionKey{}).(string)
	return ok
}

// The caller checks the authoritative row inside the mutation transaction.
// Normal dashboard requests do not carry an MCP precondition.
func CheckMCPRecordRevision(ctx context.Context, value any) error {
	expected, ok := ctx.Value(mcpRecordRevisionKey{}).(string)
	if !ok {
		return nil
	}
	actual, err := MCPRecordRevision(value)
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(actual), []byte(expected)) {
		return ErrMCPRecordChanged
	}
	return nil
}

// Catalog updates and soft deletes use the same transaction and row lock.
// Native callers only need the ID and creation time to preserve their existing
// update semantics. Conditional MCP writes also check the bounded read view.
func lockCatalogRecord[T any](tx *gorm.DB, id int, projection func(*gorm.DB) *gorm.DB) (*T, error) {
	query := lockForUpdate(tx)
	conditional := HasMCPRecordRevision(tx.Statement.Context)
	if conditional {
		query = query.Scopes(projection)
	} else {
		query = query.Select("id", "created_time")
	}
	var stored T
	if err := query.Where("id = ?", id).First(&stored).Error; err != nil {
		return nil, err
	}
	if conditional {
		if err := CheckMCPRecordRevision(tx.Statement.Context, &stored); err != nil {
			return nil, err
		}
	}
	return &stored, nil
}

func deleteCatalogRecord[T any](ctx context.Context, id int, projection func(*gorm.DB) *gorm.DB) error {
	db := DB.WithContext(ctx)
	if !HasMCPRecordRevision(ctx) {
		return db.Delete(new(T), id).Error
	}
	return db.Transaction(func(tx *gorm.DB) error {
		stored, err := lockCatalogRecord[T](tx, id, projection)
		if err != nil {
			return err
		}
		return tx.Delete(stored).Error
	})
}

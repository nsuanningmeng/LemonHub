package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMCPRevisionsProtectCatalogDataAcrossConcurrentEditsAndDeletes(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Vendor{}, &Model{}, &PrefillGroup{}))
	ctx := context.Background()
	v := Vendor{Name: "catalog vendor", Description: "first"}
	require.NoError(t, v.Insert())
	old, err := MCPRecordRevision(&v)
	require.NoError(t, err)
	observed := WithMCPRecordRevision(ctx, old)
	v.Description = "second"
	require.NoError(t, v.UpdateContext(observed))
	// A late editor can submit the same ID, even in the same timestamp
	// second, but cannot erase the committed change or remove the row.
	late := Vendor{Id: v.Id, Name: "late edit"}
	require.ErrorIs(t, late.UpdateContext(observed), ErrMCPRecordChanged)
	require.ErrorIs(t, late.DeleteContext(observed), ErrMCPRecordChanged)
	var kept Vendor
	require.NoError(t, db.First(&kept, v.Id).Error)
	assert.Equal(t, "second", kept.Description)
	fresh, err := MCPRecordRevision(&kept)
	require.NoError(t, err)
	require.NoError(t, kept.DeleteContext(WithMCPRecordRevision(ctx, fresh)))
	assert.ErrorIs(t, db.First(&Vendor{}, v.Id).Error, gorm.ErrRecordNotFound)
	require.NoError(t, db.Unscoped().First(&kept, v.Id).Error)
	assert.Equal(t, "second", kept.Description)

	m := Model{ModelName: "catalog model", Endpoints: `["openai"]`, Status: 1}
	require.NoError(t, m.Insert())
	old, err = MCPRecordRevision(&m)
	require.NoError(t, err)
	observed = WithMCPRecordRevision(ctx, old)
	const mapping = `{"legacy":{"path":"special"}}`
	require.NoError(t, db.Model(&m).Update("endpoints", mapping).Error)
	require.ErrorIs(t, m.UpdateContext(observed, false), ErrMCPRecordChanged)
	require.ErrorIs(t, m.DeleteContext(observed), ErrMCPRecordChanged)
	require.NoError(t, db.First(&m, m.Id).Error)
	assert.Equal(t, mapping, m.Endpoints)

	g := PrefillGroup{Name: "catalog group", Type: "model", Items: JSONValue(`["first"]`)}
	require.NoError(t, g.Insert())
	old, err = MCPRecordRevision(&g)
	require.NoError(t, err)
	observed = WithMCPRecordRevision(ctx, old)
	g.Items = JSONValue(`["second"]`)
	require.NoError(t, g.UpdateContext(observed))
	require.ErrorIs(t, DeletePrefillGroupContext(observed, g.Id), ErrMCPRecordChanged)
	require.NoError(t, db.First(&g, g.Id).Error)
	assert.JSONEq(t, `["second"]`, string(g.Items))
}

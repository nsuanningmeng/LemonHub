package model

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
)

func TestTaskNetworkDiagnosticAndLegacyResultAreDistinct(t *testing.T) {
	task := Task{Status: TaskStatusFailure, FailReason: "dial tcp 192.0.2.1:443: refused", Data: []byte(`{"error":{"message":"dial tcp 192.0.2.1:443: refused"}}`)}
	assert.Empty(t, task.GetResultURL())
	assert.Equal(t, kitutil.NetworkErrorMessage, task.PublicFailReason())
	assert.NotContains(t, string(task.PublicData()), "192.0.2.1")
	assert.Contains(t, string(task.Data), "192.0.2.1")
	task.Status, task.FailReason = TaskStatusSuccess, "https://192.0.2.1:3000/asset"
	assert.Equal(t, task.FailReason, task.GetResultURL())
	assert.Equal(t, task.FailReason, task.PublicFailReason())
}

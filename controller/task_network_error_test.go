package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestTaskErrorDoesNotExposeTransportDiagnostics(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	respondTaskError(c, &taskdto.TaskError{
		StatusCode: http.StatusBadGateway, Code: "dial tcp 192.0.2.1:443", Message: "lookup hidden.invalid: no such host",
		Data: map[string]any{"id": int64(9007199254740993), "error": map[string]any{"message": "MOVED 8 private:6379", "host": "private"}},
	})
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.JSONEq(t, `{"code":"Network connection failed or server not responding","message":"Network connection failed or server not responding","data":{"id":9007199254740993,"error":{"message":"Network connection failed or server not responding","host":null}}}`, w.Body.String())
	assert.Contains(t, w.Body.String(), "9007199254740993")
}

package common

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestDashboardPaginationKeepsDatabaseBounds(t *testing.T) {
	for _, test := range []struct {
		query      string
		page, size int
	}{
		{"?p=-3&page_size=-1", 1, ItemsPerPage},
		{"?p=3&ps=-1&size=17", 3, 17},
		{"?p=2&page_size=27&ps=12", 2, 27},
		{"?p=2&ps=400", 2, 100},
		{"?p=" + strconv.Itoa(math.MaxInt) + "&page_size=100", math.MaxInt / 100, 100},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/"+test.query, nil)
		page := GetPageQuery(c)
		assert.Equal(t, test.page, page.GetPage())
		assert.Equal(t, test.size, page.GetPageSize())
		assert.GreaterOrEqual(t, page.GetStartIdx(), 0)
		assert.Greater(t, page.GetEndIdx(), page.GetStartIdx())
	}
}

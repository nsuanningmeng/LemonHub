package common

import (
	"math"
	"strconv"

	"github.com/gin-gonic/gin"
)

type PageInfo struct {
	Page     int `json:"page"`      // page num 页码
	PageSize int `json:"page_size"` // page size 页大小

	Total int `json:"total"` // 总条数，后设置
	Items any `json:"items"` // 数据，后设置
}

func (p *PageInfo) GetStartIdx() int {
	return (p.Page - 1) * p.PageSize
}

func (p *PageInfo) GetEndIdx() int {
	return p.Page * p.PageSize
}

func (p *PageInfo) GetPageSize() int {
	return p.PageSize
}

func (p *PageInfo) GetPage() int {
	return p.Page
}

func (p *PageInfo) SetTotal(total int) {
	p.Total = total
}

func (p *PageInfo) SetItems(items any) {
	p.Items = items
}

func GetPageQuery(c *gin.Context) *PageInfo {
	page, err := strconv.Atoi(c.Query("p"))
	if err != nil || page < 1 {
		page = 1
	}
	size := max(1, ItemsPerPage)
	for _, name := range []string{"page_size", "ps", "size"} {
		if value, err := strconv.Atoi(c.Query(name)); err == nil && value > 0 {
			size = value
			break
		}
	}
	size = min(size, 100)
	// Both the start and end offsets must fit in an int. In GORM a
	// negative LIMIT or OFFSET removes the bound.
	return &PageInfo{Page: min(page, math.MaxInt/size), PageSize: size}
}

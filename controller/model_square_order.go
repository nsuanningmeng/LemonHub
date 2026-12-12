package controller

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

// The root-only preview includes all listed models, including private groups.
// The public catalog gets only its visible names, never the underlying totals.
func GetModelSquareOrder(c *gin.Context) {
	order := operation_setting.GetModelSquareSetting()
	days, err := strconv.Atoi(c.DefaultQuery("days", strconv.Itoa(order.SortDays)))
	if err != nil || !slices.Contains([]int{1, 7, 30}, days) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid model square order setting"})
		return
	}
	totals, err := service.GetModelUsageTotals(common.GetContextKeyInt(c, constant.ContextKeySiteId), days)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Unable to load model usage"})
		return
	}
	byName := make(map[string]model.ModelUsageTotal, len(totals))
	for _, row := range totals {
		byName[row.ModelName] = row
	}
	pricing := model.GetPricing()
	rows := make([]model.ModelUsageTotal, 0, len(pricing))
	for _, item := range pricing {
		row := byName[item.ModelName]
		row.ModelName = item.ModelName
		rows = append(rows, row)
	}
	common.ApiSuccess(c, gin.H{"order": order, "models": rows})
}

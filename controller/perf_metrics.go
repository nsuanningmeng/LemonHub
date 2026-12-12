package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

func GetPerfMetricsSummary(c *gin.Context) {
	writePerfMetricsSummary(c, service.GetUserPerformanceModelGroups(common.GetContextKeyString(c, constant.ContextKeyUserGroup)))
}

func GetDashboardPerfMetricsSummary(c *gin.Context) {
	writePerfMetricsSummary(c, service.GetDashboardPerformanceModelGroups())
}

func writePerfMetricsSummary(c *gin.Context, modelGroups map[string][]string) {
	hours := 24
	if rawHours := c.Query("hours"); rawHours != "" {
		if parsed, err := strconv.Atoi(rawHours); err == nil {
			hours = parsed
		}
	}

	writePerformanceQuery(c, performanceQueryScope{Endpoint: "summary", Hours: hours, Models: modelGroups}, func() (any, error) {
		return perfmetrics.QuerySummaryAll(hours, modelGroups)
	})
}

func GetPerfMetrics(c *gin.Context) {
	modelName := c.Query("model")
	if modelName == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "model is required",
		})
		return
	}

	hours := 24
	if rawHours := c.Query("hours"); rawHours != "" {
		if parsed, err := strconv.Atoi(rawHours); err == nil {
			hours = parsed
		}
	}

	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	activeGroups := service.GetUserPerformanceModelGroups(userGroup)[modelName]
	groupFilter := c.Query("group")
	writePerformanceQuery(c, performanceQueryScope{
		Endpoint: "detail", Hours: hours, Model: modelName, Group: groupFilter,
		Models: map[string][]string{modelName: activeGroups},
	}, func() (any, error) {
		result, err := perfmetrics.Query(perfmetrics.QueryParams{Model: modelName, Group: groupFilter, Hours: hours})
		if err != nil {
			return nil, err
		}
		result.Groups = lo.Filter(result.Groups, func(group perfmetrics.GroupResult, _ int) bool {
			return common.StringsContains(activeGroups, group.Group)
		})
		return result, nil
	})
}

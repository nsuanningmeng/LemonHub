package controller

import (
	"io"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetDeepSeekBalanceUSD(t *testing.T) {
	tests := []struct {
		name            string
		responseJSON    string
		usdExchangeRate float64
		want            float64
		wantErrContains string
	}{
		{
			name:            "prefers USD when USD precedes CNY",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"12.50"},{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			want:            12.5,
		},
		{
			name:            "prefers USD when CNY precedes USD",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"},{"currency":"USD","total_balance":"12.50"}]}`,
			usdExchangeRate: 7.3,
			want:            12.5,
		},
		{
			name:            "converts CNY when USD is absent",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			want:            10,
		},
		{
			name:            "converts CNY when USD balance is zero",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"0.00"},{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			want:            10,
		},
		{
			name:            "converts CNY when zero USD follows CNY",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"},{"currency":"USD","total_balance":"0.00"}]}`,
			usdExchangeRate: 7.3,
			want:            10,
		},
		{
			name:            "returns zero when USD balance is zero and CNY is absent",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"0.00"}]}`,
			usdExchangeRate: 7.3,
			want:            0,
		},
		{
			name:            "returns error when USD and CNY are absent",
			responseJSON:    `{"balance_infos":[{"currency":"EUR","total_balance":"10.00"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "currency USD or CNY not found",
		},
		{
			name:            "returns USD parse error instead of falling back to CNY",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"invalid"},{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "invalid syntax",
		},
		{
			name:            "rejects NaN USD balance",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"NaN"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "USD balance must be finite",
		},
		{
			name:            "rejects negative USD balance",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"-1.00"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "USD balance must be non-negative",
		},
		{
			name:            "rejects positive infinity CNY balance",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"+Inf"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "CNY balance must be finite",
		},
		{
			name:            "rejects negative CNY balance",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"-7.30"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "CNY balance must be non-negative",
		},
		{
			name:            "returns error for non-positive CNY exchange rate",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 0,
			wantErrContains: "USD exchange rate must be greater than zero",
		},
		{
			name:            "rejects NaN CNY exchange rate",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: math.NaN(),
			wantErrContains: "USD exchange rate must be finite",
		},
		{
			name:            "rejects positive infinity CNY exchange rate",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: math.Inf(1),
			wantErrContains: "USD exchange rate must be finite",
		},
		{
			name:            "rejects CNY conversion overflow",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"1.7976931348623157e+308"}]}`,
			usdExchangeRate: math.SmallestNonzeroFloat64,
			wantErrContains: "converted USD balance must be finite",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var response DeepSeekUsageResponse
			require.NoError(t, common.Unmarshal([]byte(test.responseJSON), &response))

			balance, err := getDeepSeekBalanceUSD(response, test.usdExchangeRate)
			if test.wantErrContains != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), test.wantErrContains)
				return
			}

			require.NoError(t, err)
			assert.InDelta(t, test.want, balance, 1e-12)
		})
	}
}

func TestSub2APIBalanceQueriesPreserveFiniteBalances(t *testing.T) {
	previousDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })
	for _, tc := range []struct {
		name, body string
		want       float64
		wantError  string
	}{
		{"remaining first", `{"remaining":12.5,"balance":999}`, 12.5, ""},
		{"wallet fallback", `{"balance":7}`, 7, ""},
		{"zero remains zero", `{"remaining":0,"balance":7}`, 0, ""},
		{"negative wallet is debt", `{"balance":-1}`, -1, ""},
		{"limited subscription", `{"remaining":-1,"subscription":{"daily_limit_usd":100}}`, -1, ""},
		{"unlimited subscription", `{"remaining":-1,"subscription":{}}`, 0, "unlimited subscription"},
		{"invalid key", `{"remaining":12,"isValid":false}`, 0, "invalid"},
		{"missing amount", `{"isValid":true}`, 0, "missing"},
		{"invalid amount", `{"remaining":1e999}`, 0, "cannot unmarshal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/v1/usage", r.URL.Path)
				assert.Equal(t, "Bearer upstream-test-key", r.Header.Get("Authorization"))
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()
			baseURL := upstream.URL + "/"
			channel := model.Channel{Type: constant.ChannelTypeSub2API, Key: "upstream-test-key", BaseURL: &baseURL, Balance: 42}
			require.NoError(t, db.Create(&channel).Error)
			balance, err := updateStandardChannelBalance(&channel)
			var stored model.Channel
			require.NoError(t, db.First(&stored, channel.Id).Error)
			if tc.wantError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantError)
				assert.Equal(t, 42.0, stored.Balance, "failed lookup must not overwrite the previous observation")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, balance)
			assert.Equal(t, tc.want, stored.Balance)
		})
	}
}

type balanceTransport func(*http.Request) (*http.Response, error)

func (transport balanceTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestCNYProviderBalancesStoredInUSD(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	client, err := service.GetHttpClientWithProxy("")
	require.NoError(t, err)
	oldDB, oldTransport := model.DB, client.Transport
	oldRate, oldPrice := operation_setting.USDExchangeRate, operation_setting.Price
	t.Cleanup(func() {
		model.DB, client.Transport = oldDB, oldTransport
		operation_setting.USDExchangeRate, operation_setting.Price = oldRate, oldPrice
	})
	model.DB = db
	operation_setting.Price = 1
	for _, tc := range []struct {
		name     string
		provider int
		body     string
		rate     float64
		valid    bool
	}{
		{"moonshot", constant.ChannelTypeMoonshot, `{"code":0,"status":true,"data":{"available_balance":73}}`, 7.3, true},
		{"siliconflow", constant.ChannelTypeSiliconFlow, `{"code":20000,"data":{"totalBalance":"73.00"}}`, 7.3, true},
		{"siliconflow numeric", constant.ChannelTypeSiliconFlow, `{"code":20000,"data":{"totalBalance":73}}`, 7.3, true},
		{"missing balance", constant.ChannelTypeMoonshot, `{"code":0,"status":true,"data":{}}`, 7.3, false},
		{"malformed balance", constant.ChannelTypeSiliconFlow, `{"code":20000,"data":{"totalBalance":"NaN"}}`, 7.3, false},
		{"invalid rate", constant.ChannelTypeMoonshot, `{"code":0,"status":true,"data":{"available_balance":73}}`, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation_setting.USDExchangeRate = tc.rate
			client.Transport = balanceTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			channel := model.Channel{Type: tc.provider, Key: "test-only", Balance: 42}
			require.NoError(t, db.Create(&channel).Error)
			amount, err := updateStandardChannelBalance(&channel)
			var stored model.Channel
			require.NoError(t, db.First(&stored, channel.Id).Error)
			if !tc.valid {
				assert.Error(t, err)
				assert.Equal(t, 42.0, stored.Balance)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 10.0, amount)
			assert.Equal(t, 10.0, stored.Balance)
		})
	}
}

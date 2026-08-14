package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	_ "modernc.org/sqlite"

	"venue-booking-admin/internal/models"
	"venue-booking-admin/internal/pricing"
)

// newPricedBookingTestServer 起一个只挂载预订路由的测试服务：
// 场馆基础价 100、开放 8:00-22:00，绑定一条「18-22 点晚场加价 50%」的时段规则。
// 节假日表里只登记 2026-10-01。
func newPricedBookingTestServer(t *testing.T) (*gin.Engine, models.Venue) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Dialector{DriverName: "sqlite", DSN: ":memory:"}, &gorm.Config{})
	assert.NoError(t, err)
	assert.NoError(t, db.AutoMigrate(
		&models.Venue{},
		&models.Booking{},
		&models.PricingRule{},
		&models.VenuePricingBinding{},
		&models.Holiday{},
		&models.Promotion{},
		&models.PriceLock{},
		&models.PriceAuditLog{},
		&models.GrayRelease{},
	))

	venue := models.Venue{
		Name: "城北全民健身中心篮球馆", SportType: "basketball",
		Capacity: 200, HourlyPrice: 100,
		OpenHour: 8, CloseHour: 22, Status: "open",
	}
	assert.NoError(t, db.Create(&venue).Error)
	assert.NoError(t, db.Create(&models.Holiday{Date: "2026-10-01", Name: "国庆节"}).Error)

	eveningConfig, _ := json.Marshal(models.TimeSlotConfig{StartHour: 18, EndHour: 22})
	eveningRule := models.PricingRule{
		Name: "晚场高峰加价", RuleType: models.RuleTypeTimeSlot,
		Operator: models.OperatorMultiply, Value: 1.5,
		IsActive: true, Config: string(eveningConfig),
	}
	assert.NoError(t, db.Create(&eveningRule).Error)

	ruleID := eveningRule.ID
	assert.NoError(t, db.Create(&models.VenuePricingBinding{
		VenueID: venue.ID, RuleID: &ruleID,
		Priority: 100, IsActive: true,
	}).Error)

	engine := pricing.NewEngine(db)
	h := &Handler{DB: db, Pricing: engine, LockSvc: pricing.NewLockService(db, engine)}

	router := gin.New()
	router.POST("/api/bookings", h.CreateBooking)
	return router, venue
}

// TestCreateBookingAmountUsesPricingRules 断言登记预订时的金额必须按定价规则计算，
// 而不是退化成「场馆基础价 × 小时数」。
func TestCreateBookingAmountUsesPricingRules(t *testing.T) {
	router, venue := newPricedBookingTestServer(t)

	cases := []struct {
		name           string
		bookDate       string
		startHour      int
		endHour        int
		expectedAmount float64
	}{
		{"未登记节假日的晚场按加价计费", "2026-06-23", 19, 21, 300},
		{"已登记节假日的晚场按加价计费", "2026-10-01", 19, 21, 300},
		{"未登记节假日的午场按基础价计费", "2026-06-24", 13, 15, 200},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]interface{}{
				"venue_id":      venue.ID,
				"customer_name": "陈刚",
				"phone":         "13700000000",
				"book_date":     tc.bookDate,
				"start_hour":    tc.startHour,
				"end_hour":      tc.endHour,
			})
			assert.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/bookings", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, req)

			assert.Equal(t, http.StatusCreated, recorder.Code, recorder.Body.String())

			var booking models.Booking
			assert.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &booking))
			assert.Equal(t, tc.expectedAmount, booking.Amount)
		})
	}
}

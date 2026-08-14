package pricing

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"venue-booking-admin/internal/models"
)

// holidayPricingFixture 建一个基础价 100 的场馆，绑定两条节假日类规则
// （节假日加价 1.3、工作日 9 折），并只登记 2026-10-01（节假日）
// 与 2026-09-27（调休上班日）两条节假日记录。
func holidayPricingFixture(t *testing.T) (*Engine, models.Venue) {
	t.Helper()

	db := setupTestDB(t)
	engine := NewEngine(db)

	venue := models.Venue{
		Name: "奥体中心游泳馆", SportType: "swimming",
		Capacity: 400, HourlyPrice: 100,
		OpenHour: 8, CloseHour: 22, Status: "open",
	}
	db.Create(&venue)

	db.Create(&models.Holiday{Date: "2026-10-01", Name: "国庆节", IsWorkday: false})
	db.Create(&models.Holiday{Date: "2026-09-27", Name: "国庆调休", IsWorkday: true})

	holidayConfig, _ := json.Marshal(models.HolidayConfig{IsHoliday: true})
	holidayRule := models.PricingRule{
		Name: "节假日加价", RuleType: models.RuleTypeHoliday,
		Operator: models.OperatorMultiply, Value: 1.3,
		IsActive: true, Config: string(holidayConfig),
	}
	db.Create(&holidayRule)

	workdayConfig, _ := json.Marshal(models.HolidayConfig{IsHoliday: false})
	workdayRule := models.PricingRule{
		Name: "工作日折扣", RuleType: models.RuleTypeHoliday,
		Operator: models.OperatorMultiply, Value: 0.9,
		IsActive: true, Config: string(workdayConfig),
	}
	db.Create(&workdayRule)

	db.Create(&models.VenuePricingBinding{
		VenueID: venue.ID, RuleID: pUint(holidayRule.ID),
		Priority: 95, IsActive: true,
	})
	db.Create(&models.VenuePricingBinding{
		VenueID: venue.ID, RuleID: pUint(workdayRule.ID),
		Priority: 94, IsActive: true,
	})

	return engine, venue
}

// TestCalculatePriceAcrossHolidayTable 断言查价对任意日期都能给出结果：
// 未登记在节假日表里的普通日期按工作日处理，登记为节假日的按节假日处理，
// 登记为调休上班日的同样按工作日处理。
func TestCalculatePriceAcrossHolidayTable(t *testing.T) {
	engine, venue := holidayPricingFixture(t)

	cases := []struct {
		name          string
		bookDate      string
		expectedPrice float64
		expectedRule  string
	}{
		{"未登记的普通工作日", "2026-06-23", 90, "工作日折扣"},
		{"未登记的普通周末", "2026-06-27", 90, "工作日折扣"},
		{"已登记的法定节假日", "2026-10-01", 130, "节假日加价"},
		{"已登记的调休上班日", "2026-09-27", 90, "工作日折扣"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := engine.CalculatePrice(PriceQuery{
				VenueID:   venue.ID,
				BookDate:  tc.bookDate,
				StartHour: 10,
				EndHour:   12,
			})

			require.NoError(t, err)
			require.NotNil(t, result)
			assert.Equal(t, tc.expectedPrice, result.FinalPrice)
			assert.Equal(t, tc.expectedPrice*2, result.TotalAmount)
			require.Len(t, result.AppliedRules, 1)
			assert.Equal(t, tc.expectedRule, result.AppliedRules[0].RuleName)
		})
	}
}

// TestLockPriceOnUnregisteredDate 断言未登记在节假日表里的日期同样可以锁价。
func TestLockPriceOnUnregisteredDate(t *testing.T) {
	engine, venue := holidayPricingFixture(t)
	lockSvc := NewLockService(engine.db, engine)

	lock, err := lockSvc.LockPrice(PriceQuery{
		VenueID:   venue.ID,
		BookDate:  "2026-06-23",
		StartHour: 10,
		EndHour:   12,
	}, "127.0.0.1")

	require.NoError(t, err)
	require.NotNil(t, lock)
	assert.Equal(t, 90.0, lock.LockedPrice)
	assert.Equal(t, 180.0, lock.LockedAmount)
}

// TestSimulateDayPriceOnUnregisteredDate 断言未登记在节假日表里的日期
// 仍能给出覆盖整个开放时段的价格曲线。
func TestSimulateDayPriceOnUnregisteredDate(t *testing.T) {
	engine, venue := holidayPricingFixture(t)

	hourPrices, err := engine.SimulateDayPrice(venue.ID, "2026-06-23", 0.5, "")
	require.NoError(t, err)
	require.Len(t, hourPrices, 14)
	for _, hp := range hourPrices {
		assert.Equal(t, 90.0, hp.Price)
	}
}

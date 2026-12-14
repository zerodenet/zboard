package handler

import (
	"context"
	"errors"
	"github.com/zerodenet/zboard/backend/internal/readtiming"
	"net/http"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/metering"
	"github.com/zerodenet/zboard/backend/internal/capabilities/observability"
)

const (
	dashboardRangeToday  = "today"
	dashboardRange7Days  = "7d"
	dashboardRange30Days = "30d"
	dashboardRangeMonth  = "month"
)

type dashboardPeriod = observability.DashboardPeriod
type dashboardBusinessOverview = observability.DashboardBusiness
type dashboardServiceOverview = observability.DashboardService
type dashboardSubscriptionHealth = observability.DashboardSubscriptionHealth
type dashboardAttentionOverview = observability.DashboardAttention
type dashboardInfrastructureOverview = observability.DashboardInfrastructure
type dashboardCoverage = observability.DashboardCoverage
type dashboardTrendPoint = observability.DashboardTrendPoint

type dashboardTrendRow struct {
	BucketStart  string `gorm:"column:bucket_start"`
	RevenueCents int64  `json:"revenue_cents" gorm:"column:revenue_cents"`
	PaidOrders   int64  `json:"paid_orders" gorm:"column:paid_orders"`
	NewOrders    int64  `json:"new_orders" gorm:"column:new_orders"`
	RenewOrders  int64  `json:"renew_orders" gorm:"column:renew_orders"`
}

type dashboardOverviewResponse struct {
	Period         dashboardPeriod                 `json:"period"`
	Business       dashboardBusinessOverview       `json:"business"`
	Service        dashboardServiceOverview        `json:"service"`
	Subscriptions  dashboardSubscriptionHealth     `json:"subscriptions"`
	Attention      dashboardAttentionOverview      `json:"attention"`
	Infrastructure dashboardInfrastructureOverview `json:"infrastructure"`
	Coverage       dashboardCoverage               `json:"coverage"`
	Trend          []dashboardTrendPoint           `json:"trend"`
	AsOf           time.Time                       `json:"as_of"`
}

// DashboardOverviewHandler is the period-aware operations read model used by
// the admin dashboard. Historical execution failures deliberately do not feed
// Attention; each attention counter represents a condition that is unresolved
// in current domain state.
func (h *handlers) DashboardOverviewHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	now := time.Now().UTC()
	location := h.systemTimezoneLocation()
	period, err := resolveDashboardPeriodInLocation(r.URL.Query().Get("range"), now, location)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}

	response, err := h.loadDashboardOverview(r.Context(), period, now, location)
	if err != nil {
		ServerError(w, err)
		return
	}
	OK(w, response)
}

func resolveDashboardPeriod(raw string, now time.Time) (dashboardPeriod, error) {
	return resolveDashboardPeriodInLocation(raw, now, time.UTC)
}

func (h *handlers) loadDashboardOverview(ctx context.Context, period dashboardPeriod, now time.Time, location *time.Location) (dashboardOverviewResponse, error) {
	calendarBuckets := dashboardCalendarBuckets(period, location)
	buckets := make([]observability.DashboardTrendBucket, 0, len(calendarBuckets))
	for _, bucket := range calendarBuckets {
		buckets = append(buckets, observability.DashboardTrendBucket{Key: bucket.Key, StartUTC: bucket.StartUTC, EndUTC: bucket.EndUTC})
	}
	defer readtiming.Start(ctx, "dashboard_full")()
	snapshot, err := h.services.Dashboard.Load(ctx, period, now, buckets)
	if err != nil {
		return dashboardOverviewResponse{}, err
	}
	snapshot.Infrastructure = h.enrichDashboardInfrastructure(ctx, snapshot.Infrastructure)
	return dashboardOverviewResponse{Period: period, Business: snapshot.Business, Service: snapshot.Service, Subscriptions: snapshot.Subscriptions, Attention: snapshot.Attention, Infrastructure: snapshot.Infrastructure, Coverage: snapshot.Coverage, Trend: snapshot.Trend, AsOf: now}, nil
}

func (h *handlers) enrichDashboardInfrastructure(ctx context.Context, infra observability.DashboardInfrastructure) observability.DashboardInfrastructure {
	infra.ManagedNodes = infra.SSHVerified
	onlineIDs := h.controlLinkHub().OnlineNodeIDs()
	if len(onlineIDs) == 0 || h.db == nil {
		return infra
	}
	var counts struct {
		ControlOnline     int64
		ControlWithoutSSH int64
	}
	err := h.db.WithContext(ctx).Table("nodes").
		Select(`COUNT(*) AS control_online, COALESCE(SUM(CASE WHEN ssh_verified_at IS NULL OR ssh_host_key_fingerprint = '' THEN 1 ELSE 0 END), 0) AS control_without_ssh`).
		Where("id IN ? AND lifecycle_status <> ?", onlineIDs, "archived").
		Scan(&counts).Error
	if err != nil {
		return infra
	}
	infra.ControlLinkOnline = counts.ControlOnline
	infra.ManagedNodes = infra.SSHVerified + counts.ControlWithoutSSH
	if infra.NodesTotal > 0 && infra.ManagedNodes > infra.NodesTotal {
		infra.ManagedNodes = infra.NodesTotal
	}
	return infra
}

func buildDashboardTrendPoints(period dashboardPeriod, rows []dashboardTrendRow) []dashboardTrendPoint {
	points := make([]dashboardTrendPoint, 0, 30)
	byBucket := make(map[string]dashboardTrendRow, len(rows))
	for _, row := range rows {
		key := normalizeDashboardBucketKey(period.Bucket, row.BucketStart)
		if key != "" {
			byBucket[key] = row
		}
	}
	step := time.Hour
	cursor := period.From.Truncate(time.Hour)
	end := period.To.Truncate(time.Hour)
	if period.Bucket != "hour" {
		step = 24 * time.Hour
		cursor = time.Date(period.From.Year(), period.From.Month(), period.From.Day(), 0, 0, 0, 0, time.UTC)
		end = time.Date(period.To.Year(), period.To.Month(), period.To.Day(), 0, 0, 0, 0, time.UTC)
	}
	for !cursor.After(end) {
		key := dashboardBucketKey(period.Bucket, cursor)
		row := byBucket[key]
		points = append(points, dashboardTrendPoint{
			BucketStart:  cursor,
			RevenueCents: row.RevenueCents,
			PaidOrders:   row.PaidOrders,
			NewOrders:    row.NewOrders,
			RenewOrders:  row.RenewOrders,
		})
		cursor = cursor.Add(step)
	}
	return points
}

func dashboardBucketKey(bucket string, value time.Time) string {
	value = value.UTC()
	if bucket == "hour" {
		return value.Format("2006-01-02 15:00:00")
	}
	return value.Format("2006-01-02 00:00:00")
}

func normalizeDashboardBucketKey(bucket, raw string) string {
	raw = strings.TrimSpace(raw)
	layouts := []string{"2006-01-02 15:04:05", time.RFC3339, "2006-01-02"}
	for _, layout := range layouts {
		parsed, err := time.ParseInLocation(layout, raw, time.UTC)
		if err == nil {
			return dashboardBucketKey(bucket, parsed)
		}
	}
	return ""
}

// Focused views omit unrelated fields entirely, so missing history cannot look
// like a zero current value. as_of is the read start, not an event watermark.
func (h *handlers) loadDashboardView(ctx context.Context, period dashboardPeriod, now time.Time, location *time.Location, view string) (any, error) {
	buckets := []observability.DashboardTrendBucket{}
	if view == "trend" {
		for _, b := range dashboardCalendarBuckets(period, location) {
			buckets = append(buckets, observability.DashboardTrendBucket{Key: b.Key, StartUTC: b.StartUTC, EndUTC: b.EndUTC})
		}
	}
	defer readtiming.Start(ctx, "dashboard_"+view)()
	snapshot, err := h.services.Dashboard.View(ctx, period, now, buckets, view)
	if err != nil {
		return nil, err
	}
	switch view {
	case "current":
		snapshot.Infrastructure = h.enrichDashboardInfrastructure(ctx, snapshot.Infrastructure)
		return map[string]any{"as_of": now, "active_subscriptions": snapshot.Business.ActiveSubscriptions,
			"service":       map[string]any{"active_subscriptions": snapshot.Service.ActiveSubscriptions, "active_flows": snapshot.Service.ActiveFlows, "observed_active_subscriptions": snapshot.Service.ObservedActiveSubscriptions, "observed_active_flows": snapshot.Service.ObservedActiveFlows, "online_nodes": snapshot.Service.OnlineNodes, "enabled_nodes": snapshot.Service.EnabledNodes},
			"subscriptions": snapshot.Subscriptions, "attention": snapshot.Attention, "infrastructure": snapshot.Infrastructure, "coverage": snapshot.Coverage}, nil
	case "statistics":
		b := snapshot.Business
		return map[string]any{"as_of": now, "period": period, "business": map[string]any{
			"revenue_cents": b.RevenueCents, "previous_revenue_cents": b.PreviousRevenueCents, "paid_orders": b.PaidOrders, "previous_paid_orders": b.PreviousPaidOrders,
			"new_orders": b.NewOrders, "renew_orders": b.RenewOrders, "previous_renew_orders": b.PreviousRenewOrders, "new_users": b.NewUsers, "previous_new_users": b.PreviousNewUsers,
			"new_subscriptions": b.NewSubscriptions, "previous_new_subscriptions": b.PreviousNewSubscriptions, "currency": b.Currency, "mixed_currency": b.MixedCurrency},
			"traffic": map[string]int64{"traffic_bytes": snapshot.Service.TrafficBytes, "previous_traffic_bytes": snapshot.Service.PreviousTrafficBytes}}, nil
	default:
		return map[string]any{"as_of": now, "period": period, "trend": snapshot.Trend, "currency": snapshot.TrendCurrency, "mixed_currency": snapshot.TrendMixedCurrency}, nil
	}
}

func dashboardReadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, metering.ErrUsageProjectionPending):
		writeCapabilityError(w, http.StatusServiceUnavailable, err.Error(), "usage_projection_pending")
	case errors.Is(err, context.DeadlineExceeded):
		writeCapabilityError(w, http.StatusGatewayTimeout, "工作台读取超时，请重试。", "deadline_exceeded")
	case errors.Is(err, context.Canceled):
		writeCapabilityError(w, http.StatusRequestTimeout, "工作台读取已取消。", "deadline_exceeded")
	default:
		writeCapabilityError(w, http.StatusInternalServerError, "工作台暂时无法读取，请重试。", "unavailable")
	}
}

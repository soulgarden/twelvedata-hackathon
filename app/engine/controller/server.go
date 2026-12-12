// Package controller adapts the generated HTTP API to the alert engine.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller/api"
	"github.com/soulgarden/twelvedata-hackathon/web"
)

const (
	internalError       = "internal server error"
	parameterError      = "invalid path or query parameter"
	missingRule         = "rule_id: rule not found"
	serviceUnavailable  = "service unavailable"
	storageUnavailable  = "storage unavailable"
	requestPanic        = "request panic"
	storageFailure      = "storage operation failed"
	routeKey            = "route"
	detectionFormat     = "2006-01-02T15:04:05.000000Z"
	defaultBacktestDays = 30
)

type Service interface {
	Create(context.Context, string, engine.Rule) (string, error)
	List(context.Context, string) ([]engine.Rule, error)
	Delete(context.Context, string, string) error
	Alerts(context.Context, string, string) ([]engine.Alert, error)
	Backtest(context.Context, string, string, int) ([]engine.BacktestAlert, error)
	Submit(context.Context, []engine.Tick) error
}

type server struct{ svc Service }

func New(svc Service) http.Handler {
	router := gin.New()
	router.UseRawPath = true
	router.UnescapePathValues = false
	router.ContextWithFallback = true
	router.Use(recoverRequest, requestSchemas().validateRequest)

	handler := api.NewStrictHandlerWithOptions(server{svc}, nil, api.StrictGinServerOptions{
		RequestErrorHandlerFunc: func(c *gin.Context, _ error) {
			fail(c, http.StatusBadRequest, invalidJSON)
		},
		HandlerErrorFunc: serviceError,
		ResponseErrorHandlerFunc: func(c *gin.Context, _ error) {
			fail(c, http.StatusInternalServerError, internalError)
		},
	})
	api.RegisterHandlersWithOptions(router, handler, api.GinServerOptions{
		ErrorHandler: func(c *gin.Context, _ error, status int) {
			fail(c, status, parameterError)
		},
	})
	router.NoRoute(gin.WrapF(web.Serve))
	return router
}

func fail(c *gin.Context, status int, reason string) {
	if !c.Writer.Written() {
		c.AbortWithStatusJSON(status, api.ApiError{Error: reason})
	}
}

func recoverRequest(c *gin.Context) {
	defer func() {
		if recover() != nil {
			// Do not log request data, credentials, or the panic payload.
			slog.Error(requestPanic, routeKey, c.FullPath())
			fail(c, http.StatusInternalServerError, internalError)
		}
	}()
	c.Next()
}

func serviceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, engine.ErrInvalid):
		fail(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, engine.ErrNotFound):
		fail(c, http.StatusNotFound, missingRule)
	case errors.Is(err, engine.ErrUnavailable):
		fail(c, http.StatusServiceUnavailable, serviceUnavailable)
	default:
		// Storage errors may include the database URL or request values.
		slog.Error(storageFailure, routeKey, c.FullPath())
		fail(c, http.StatusServiceUnavailable, storageUnavailable)
	}
}

func (s server) CreateRule(ctx context.Context, req api.CreateRuleRequestObject) (api.CreateRuleResponseObject, error) {
	raw, err := req.Body.Condition.MarshalJSON()
	if err != nil {
		return nil, err
	}
	id, err := s.svc.Create(ctx, req.UserId, engine.Rule{
		Name: req.Body.Name, Symbols: req.Body.Symbols, Condition: raw,
	})
	if err != nil {
		return nil, err
	}
	return api.CreateRule201JSONResponse{RuleId: id}, nil
}

func (s server) ListRules(ctx context.Context, req api.ListRulesRequestObject) (api.ListRulesResponseObject, error) {
	rules, err := s.svc.List(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	result := make([]api.Rule, len(rules))
	for i, rule := range rules {
		result[i] = api.Rule{RuleId: rule.ID, Name: rule.Name, Symbols: rule.Symbols}
		if err := json.Unmarshal(rule.Condition, &result[i].Condition); err != nil {
			return nil, err
		}
	}
	return api.ListRules200JSONResponse{Rules: result}, nil
}

func (s server) DeleteRule(ctx context.Context, req api.DeleteRuleRequestObject) (api.DeleteRuleResponseObject, error) {
	if err := s.svc.Delete(ctx, req.UserId, req.RuleId); err != nil {
		return nil, err
	}
	return api.DeleteRule204Response{}, nil
}

func (s server) ListAlerts(ctx context.Context, req api.ListAlertsRequestObject) (api.ListAlertsResponseObject, error) {
	var since string
	if req.Params.Since != nil {
		since = *req.Params.Since
	}
	alerts, err := s.svc.Alerts(ctx, req.UserId, since)
	if err != nil {
		return nil, err
	}
	result := make([]api.Alert, len(alerts))
	for i, alert := range alerts {
		result[i] = api.Alert{
			AlertId: alert.ID, RuleId: alert.RuleID, Symbol: alert.Symbol,
			TriggeredAt: alert.TriggeredAt, DetectedAt: detectionTime(alert.DetectedAt),
			Values: alert.Values,
		}
	}
	return api.ListAlerts200JSONResponse{Alerts: result}, nil
}

func detectionTime(t time.Time) string {
	if t.Nanosecond()%1000 != 0 {
		return t.UTC().Format(time.RFC3339Nano)
	}
	return t.UTC().Format(detectionFormat)
}

func (s server) BacktestRule(ctx context.Context, req api.BacktestRuleRequestObject) (api.BacktestRuleResponseObject, error) {
	days := defaultBacktestDays
	if req.Params.Days != nil {
		days = *req.Params.Days
	}
	alerts, err := s.svc.Backtest(ctx, req.UserId, req.RuleId, days)
	if err != nil {
		return nil, err
	}
	result := make([]api.BacktestAlert, len(alerts))
	for i, alert := range alerts {
		result[i] = api.BacktestAlert{Symbol: alert.Symbol, Values: alert.Values}
		if err := result[i].TriggeredAt.UnmarshalText([]byte(alert.Date)); err != nil {
			return nil, engine.ErrUnavailable
		}
	}
	return api.BacktestRule200JSONResponse{Alerts: result}, nil
}

func (s server) SubmitTicks(ctx context.Context, req api.SubmitTicksRequestObject) (api.SubmitTicksResponseObject, error) {
	ticks := make([]engine.Tick, len(req.Body.Ticks))
	for i, tick := range req.Body.Ticks {
		ticks[i] = engine.Tick{Symbol: tick.Symbol, Price: tick.Price, Timestamp: tick.Timestamp}
	}
	if err := s.svc.Submit(ctx, ticks); err != nil {
		return nil, err
	}
	return api.SubmitTicks200JSONResponse{Accepted: len(ticks)}, nil
}

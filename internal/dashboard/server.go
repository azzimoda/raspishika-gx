package dashboard

import (
	"context"
	_ "embed"
	"fmt"
	"net/http"
	"time"

	"github.com/azzimoda/raspishika-gx/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

//go:embed dashboard.html
var dashboardHTML string

// Server is the HTTP dashboard server. It requires a single admin token for
// all endpoints and serves the web dashboard plus a JSON API.
type Server struct {
	stats   *service.StatsService
	token   string
	engine  *gin.Engine
	httpSrv *http.Server
	addr    string
}

// NewServer builds a dashboard server bound to addr (host:port). All endpoints
// are protected by token auth: the token must be passed as ?token= query
// parameter or Authorization: Bearer header.
func NewServer(stats *service.StatsService, token string) *Server {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.Use(tokenAuthMiddleware(token))

	engine.GET("/", func(c *gin.Context) {
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.String(http.StatusOK, dashboardHTML)
	})

	api := engine.Group("/api")
	api.GET("/stats", func(c *gin.Context) {
		period := c.DefaultQuery("period", "1d")
		spec, ok := ParsePeriodSpec(period)
		if !ok {
			spec, _ = ParsePeriodSpec("1d")
		}

		ctx := c.Request.Context()
		general, err := stats.GetGeneralStats(ctx, spec.Start, spec.End)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to get general stats: %v", err)})
			return
		}
		config, err := stats.GetConfigStats(ctx)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to get config stats: %v", err)})
			return
		}
		errors, err := stats.GetErrorStats(ctx, spec.Start, spec.End)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to get error stats: %v", err)})
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"period":  GeneralPeriodLabel(spec),
			"general": general,
			"config":  config,
			"errors":  errors,
		})
	})

	api.GET("/export", func(c *gin.Context) {
		period := c.DefaultQuery("period", "1d")
		spec, ok := ParsePeriodSpec(period)
		if !ok {
			spec, _ = ParsePeriodSpec("1d")
		}

		ctx := c.Request.Context()
		general, err := stats.GetGeneralStats(ctx, spec.Start, spec.End)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to get general stats: %v", err)})
			return
		}
		config, err := stats.GetConfigStats(ctx)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to get config stats: %v", err)})
			return
		}
		errors, err := stats.GetErrorStats(ctx, spec.Start, spec.End)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to get error stats: %v", err)})
			return
		}

		payload, err := ExportStatsPayload(general, config, errors, spec)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to build export payload: %v", err)})
			return
		}

		c.Header("Content-Type", "application/json")
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%s", ExportFilename(spec)))
		c.Data(http.StatusOK, "application/json", payload)
	})

	return &Server{
		stats:  stats,
		token:  token,
		engine: engine,
		addr:   "0.0.0.0:8081",
	}
}

func tokenAuthMiddleware(token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Accept token from query parameter or Bearer header.
		reqToken := c.Query("token")
		if reqToken == "" {
			reqToken = c.GetHeader("Authorization")
			if reqToken != "" {
				reqToken = stripBearerPrefix(reqToken)
			}
		}
		if reqToken == "" || reqToken != token {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
	}
}

func stripBearerPrefix(authHeader string) string {
	const prefix = "Bearer "
	if len(authHeader) > len(prefix) && authHeader[:len(prefix)] == prefix {
		return authHeader[len(prefix):]
	}
	return ""
}

// Run starts the HTTP server and blocks until ctx is done.
func (s *Server) Run(ctx context.Context) error {
	s.httpSrv = &http.Server{
		Addr:              s.addr,
		Handler:           s.engine,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Info().Str("addr", s.addr).Msg("Dashboard HTTP server listening")
		if err := s.httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error().Err(err).Msg("Dashboard HTTP server failed")
		}
	}()

	<-ctx.Done()
	return nil
}

// Shutdown gracefully stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.httpSrv == nil {
		return nil
	}
	return s.httpSrv.Shutdown(ctx)
}

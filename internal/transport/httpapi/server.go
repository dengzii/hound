package httpapi

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/observability"
	"github.com/dengzii/hound/internal/ports"
)

type ReadinessCheck func(context.Context) error

type Options struct {
	Listen       string
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	MaxBodyBytes int64
	AdminEnabled bool
	AdminFS      fs.FS
	API          application.API
	UploadStore  ports.UploadStore
	Readiness    ReadinessCheck
	Logger       *slog.Logger
	Metrics      *observability.Registry
	MetricsPath  string
}

type Server struct {
	server *http.Server
}

func New(options Options) (*Server, error) {
	if options.API == nil {
		return nil, fmt.Errorf("application API is required")
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.Metrics != nil {
		options.MetricsPath = strings.TrimSpace(options.MetricsPath)
		if !validMetricsPath(options.MetricsPath) {
			return nil, fmt.Errorf("metrics path %q is invalid or conflicts with a reserved route", options.MetricsPath)
		}
	}

	gin.SetMode(gin.ReleaseMode)
	binding.EnableDecoderDisallowUnknownFields = true
	binding.EnableDecoderUseNumber = true

	engine := gin.New()
	engine.Use(logRequests(options.Logger, options.Metrics), recoverPanic(options.Logger))
	handler := &handler{
		api:          options.API,
		readiness:    options.Readiness,
		logger:       options.Logger,
		maxBodyBytes: options.MaxBodyBytes,
		uploadStore:  options.UploadStore,
	}
	handler.registerRoutes(engine)
	if options.Metrics != nil {
		engine.GET(options.MetricsPath, gin.WrapH(options.Metrics))
	}

	if options.AdminEnabled {
		if options.AdminFS == nil {
			return nil, fmt.Errorf("admin filesystem is required when admin UI is enabled")
		}
		engine.GET("/", redirectToAdmin)
		engine.GET("/admin", redirectToAdmin)
		engine.StaticFS("/admin", http.FS(options.AdminFS))
	}

	return &Server{server: &http.Server{
		Addr:         options.Listen,
		Handler:      engine,
		ReadTimeout:  options.ReadTimeout,
		WriteTimeout: options.WriteTimeout,
		IdleTimeout:  options.IdleTimeout,
	}}, nil
}

func validMetricsPath(path string) bool {
	return strings.HasPrefix(path, "/") && path != "/" && path != "/healthz" && path != "/readyz" &&
		!strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/admin")
}

func (server *Server) ListenAndServe() error {
	return server.server.ListenAndServe()
}

func (server *Server) Shutdown(ctx context.Context) error {
	return server.server.Shutdown(ctx)
}

func (server *Server) Addr() string {
	return server.server.Addr
}

func redirectToAdmin(contextValue *gin.Context) {
	contextValue.Redirect(http.StatusTemporaryRedirect, "/admin/")
}

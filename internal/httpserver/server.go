package httpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/OVINC-CN/PingProber/internal/logging"
)

const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 10 * time.Second
	idleTimeout       = 60 * time.Second
	maxHeaderBytes    = 16 << 10
)

// Server exposes metrics and health endpoints with bounded HTTP timeouts.
type Server struct {
	address string
	server  *http.Server
	ready   atomic.Bool
	errors  chan error
}

func New(address string, metricsHandler http.Handler, logger logging.Logger) *Server {
	mux := http.NewServeMux()
	server := &Server{
		address: address,
		errors:  make(chan error, 1),
	}
	mux.Handle("/metrics", methodHandler(metricsHandler))
	mux.Handle("/healthz", methodHandler(http.HandlerFunc(server.health)))
	mux.Handle("/readyz", methodHandler(http.HandlerFunc(server.readiness)))

	server.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          log.New(errorLogWriter{logger: logger}, "", 0),
	}
	return server
}

// Start binds the TCP listener synchronously, then serves in the background.
func (s *Server) Start() error {
	listener, err := net.Listen("tcp", s.address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.address, err)
	}
	go func() {
		if err := s.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			select {
			case s.errors <- fmt.Errorf("serve HTTP: %w", err):
			default:
			}
		}
	}()
	return nil
}

func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
}

func (s *Server) Errors() <-chan error {
	return s.errors
}

func (s *Server) Shutdown(ctx context.Context) error {
	if err := s.server.Shutdown(ctx); err != nil {
		shutdownErr := fmt.Errorf("shut down HTTP server: %w", err)
		if closeErr := s.server.Close(); closeErr != nil {
			return errors.Join(shutdownErr, fmt.Errorf("force close HTTP server: %w", closeErr))
		}
		return shutdownErr
	}
	return nil
}

func (s *Server) health(writer http.ResponseWriter, _ *http.Request) {
	writeStatus(writer, http.StatusOK, "ok\n")
}

func (s *Server) readiness(writer http.ResponseWriter, _ *http.Request) {
	if !s.ready.Load() {
		writeStatus(writer, http.StatusServiceUnavailable, "not ready\n")
		return
	}
	writeStatus(writer, http.StatusOK, "ready\n")
}

func writeStatus(writer http.ResponseWriter, status int, body string) {
	writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	writer.WriteHeader(status)
	_, _ = writer.Write([]byte(body))
}

func methodHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			writer.Header().Set("Allow", "GET, HEAD")
			writeStatus(writer, http.StatusMethodNotAllowed, "method not allowed\n")
			return
		}
		next.ServeHTTP(writer, request)
	})
}

type errorLogWriter struct {
	logger logging.Logger
}

func (w errorLogWriter) Write(data []byte) (int, error) {
	message := strings.TrimSpace(string(data))
	if message != "" {
		w.logger.Errorf("HTTP server: %s", message)
	}
	return len(data), nil
}

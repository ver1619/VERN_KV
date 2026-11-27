// Core network server lifecycle managing concurrent TCP RESP2 and HTTP REST listeners, vector store initialization, and Basic/AUTH credentials.
package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/ver1619/VERN_KV/engine"
	"github.com/ver1619/VERN_KV/vector"
)

// Config configures the VernKV network server.
type Config struct {
	RESPAddr string
	HTTPAddr string
}

// Server exposes a VernKV database over Redis RESP2 (TCP) and HTTP JSON.
type Server struct {
	db    *engine.DB
	creds *engine.Credentials
	cfg   Config

	vecOnce  sync.Once
	vecStore *vector.Store
	vecErr   error

	respLn  net.Listener
	httpLn  net.Listener
	httpSrv *http.Server

	wg     sync.WaitGroup
	quit   chan struct{}
	quitMu sync.Mutex
	closed bool
}

// New creates a new network Server backed by db.
// If creds is non-nil with a PasswordHash, both RESP (AUTH) and HTTP (Basic Auth) enforce authentication.
func New(db *engine.DB, creds *engine.Credentials, cfg Config) *Server {
	return &Server{
		db:    db,
		creds: creds,
		cfg:   cfg,
		quit:  make(chan struct{}),
	}
}

// Start begins listening on the configured RESP and HTTP addresses (non-blocking).
func (s *Server) Start() error {
	if _, err := s.vectors(); err != nil {
		return err
	}

	if s.cfg.RESPAddr != "" {
		ln, err := net.Listen("tcp", s.cfg.RESPAddr)
		if err != nil {
			return err
		}
		s.respLn = ln
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveRESP(ln)
		}()
	}

	if s.cfg.HTTPAddr != "" {
		ln, err := net.Listen("tcp", s.cfg.HTTPAddr)
		if err != nil {
			_ = s.Shutdown(context.Background())
			return err
		}
		s.httpLn = ln
		s.httpSrv = &http.Server{
			Handler:           s.HTTPHandler(),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      15 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			if err := s.httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				// Server stopped unexpectedly; nothing else to propagate after Start returns.
			}
		}()
	}

	return nil
}

// RESPAddr returns the bound RESP listener address, or "" if disabled.
func (s *Server) RESPAddr() string {
	if s.respLn == nil {
		return ""
	}
	return s.respLn.Addr().String()
}

// HTTPAddr returns the bound HTTP listener address, or "" if disabled.
func (s *Server) HTTPAddr() string {
	if s.httpLn == nil {
		return ""
	}
	return s.httpLn.Addr().String()
}

func (s *Server) vectors() (*vector.Store, error) {
	s.vecOnce.Do(func() {
		s.vecStore, s.vecErr = vector.OpenStore(s.db)
	})
	return s.vecStore, s.vecErr
}

// Shutdown gracefully stops RESP and HTTP listeners and waits for active handlers.
func (s *Server) Shutdown(ctx context.Context) error {
	s.quitMu.Lock()
	if s.closed {
		s.quitMu.Unlock()
		return nil
	}
	s.closed = true
	close(s.quit)
	s.quitMu.Unlock()

	var firstErr error
	if s.respLn != nil {
		if err := s.respLn.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.httpSrv != nil {
		if err := s.httpSrv.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.wg.Wait()
	return firstErr
}

func (s *Server) requiresAuth() bool {
	return s.creds != nil && s.creds.PasswordHash != ""
}

func (s *Server) verifyCredentials(username, password string) bool {
	if !s.requiresAuth() {
		return true
	}
	if s.creds.Username != "" {
		if subtle.ConstantTimeCompare([]byte(username), []byte(s.creds.Username)) != 1 {
			return false
		}
	}
	return engine.VerifyPassword(password, s.creds.PasswordHash)
}

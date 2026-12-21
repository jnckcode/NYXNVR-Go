/*
 * @file settings.go
 * @description Service pengelolaan konfigurasi dinamis (Zero-Config UI): validasi ai_mode (pure_nvr|ai), path sanitization, auto-create direktori, dan listener hot-reload.
 * @functions NewSettingsService, GetAll, Get, Update, Subscribe
 * @dependencies context, errors, fmt, os, path/filepath, strconv, strings, sync, internal/db
 */

package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/db"
)

// SettingsService manages dynamic runtime settings stored in SQLite with validation and change notifications.
type SettingsService struct {
	repo *db.SettingsRepo
	mu   sync.RWMutex
	subs []chan map[string]string
}

func NewSettingsService(repo *db.SettingsRepo) *SettingsService {
	return &SettingsService{repo: repo}
}

// GetAll returns all persisted settings merged with defaults.
func (s *SettingsService) GetAll(ctx context.Context) (map[string]string, error) {
	stored, err := s.repo.GetAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(db.DefaultSettings)+len(stored))
	for k, v := range db.DefaultSettings {
		out[k] = v
	}
	for k, v := range stored {
		out[k] = v
	}
	return out, nil
}

// Get returns a single setting value, falling back to DefaultSettings.
func (s *SettingsService) Get(ctx context.Context, key string) (string, error) {
	v, ok, err := s.repo.Get(ctx, key)
	if err != nil {
		return "", err
	}
	if ok {
		return v, nil
	}
	return db.DefaultSettings[key], nil
}

// Update validates and persists setting changes, then broadcasts updated keys to subscribers (non-blocking).
func (s *SettingsService) Update(ctx context.Context, incoming map[string]string) (map[string]string, error) {
	sanitized := make(map[string]string, len(incoming))
	for rawKey, rawVal := range incoming {
		key := strings.TrimSpace(rawKey)
		val := strings.TrimSpace(rawVal)
		if key == "" {
			continue
		}

		switch key {
		case "ai_mode":
			val = strings.ToLower(val)
			if val != "pure_nvr" && val != "ai" {
				return nil, fmt.Errorf("invalid ai_mode %q: must be 'pure_nvr' or 'ai'", val)
			}
		case "ai_model_family":
			val = strings.ToLower(val)
			if val != "auto" && val != "yolov8n" && val != "yolo26n" {
				return nil, fmt.Errorf("invalid ai_model_family %q: must be 'auto', 'yolov8n', or 'yolo26n'", val)
			}
		case "recording_path":
			clean, err := sanitizeDirPath(val, true)
			if err != nil {
				return nil, fmt.Errorf("invalid recording_path: %w", err)
			}
			val = clean
		case "ai_model_path":
			clean, err := sanitizeFilePath(val)
			if err != nil {
				return nil, fmt.Errorf("invalid ai_model_path: %w", err)
			}
			val = clean
		case "disk_threshold_percent":
			n, err := strconv.Atoi(val)
			if err != nil || n < 50 || n > 98 {
				return nil, fmt.Errorf("disk_threshold_percent must be between 50 and 98")
			}
			val = strconv.Itoa(n)
		case "retention_hours":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("retention_hours must be >= 1")
			}
			val = strconv.Itoa(n)
		}
		sanitized[key] = val
	}

	if err := s.repo.SetMany(ctx, sanitized); err != nil {
		return nil, err
	}

	s.notify(sanitized)
	return s.GetAll(ctx)
}

// Subscribe returns a buffered channel receiving changed setting maps (hot-reload trigger).
func (s *SettingsService) Subscribe() <-chan map[string]string {
	ch := make(chan map[string]string, 4)
	s.mu.Lock()
	s.subs = append(s.subs, ch)
	s.mu.Unlock()
	return ch
}

func (s *SettingsService) notify(changed map[string]string) {
	if len(changed) == 0 {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ch := range s.subs {
		cp := make(map[string]string, len(changed))
		for k, v := range changed {
			cp[k] = v
		}
		select {
		case ch <- cp:
		default:
		}
	}
}

func sanitizeDirPath(p string, create bool) (string, error) {
	if p == "" {
		return "", fmt.Errorf("path cannot be empty")
	}
	if strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("path contains null byte")
	}
	clean := filepath.Clean(p)
	if create {
		if err := os.MkdirAll(clean, 0o755); err != nil {
			return "", fmt.Errorf("cannot create directory %q: %w", clean, err)
		}
	}
	return clean, nil
}

func sanitizeFilePath(p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("path cannot be empty")
	}
	if strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("path contains null byte")
	}
	return filepath.Clean(p), nil
}


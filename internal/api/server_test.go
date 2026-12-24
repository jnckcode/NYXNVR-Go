/*
 * @file server_test.go
 * @description Regression test untuk memastikan registrasi route ServeMux di NewServer tidak pernah panic karena konflik pattern.
 * @functions TestNewServerNoRoutePanic
 * @dependencies testing, internal/api, internal/config
 */

package api

import (
	"testing"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/config"
)

func TestNewServerNoRoutePanic(t *testing.T) {
	srv := NewServer(Deps{Config: config.DefaultConfig()})
	if srv == nil || srv.Handler == nil {
		t.Fatal("expected initialized HTTP server")
	}
}

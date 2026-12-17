package cdp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestRunningGranolaWithoutCDPIsNotRelaunched(t *testing.T) {
	targets, shouldLaunch, err := targetsForProcesses([]int{123}, func() ([]CDPTarget, error) {
		return nil, errors.New("connection refused")
	})
	if err == nil || !strings.Contains(err.Error(), "refusing to close or relaunch it") {
		t.Fatalf("targetsForProcesses() error = %v, want a no-relaunch error", err)
	}
	if shouldLaunch {
		t.Fatal("targetsForProcesses() requested a new Granola launch while one is already running")
	}
	if len(targets) != 0 {
		t.Fatalf("targetsForProcesses() targets = %v, want none", targets)
	}
}

func TestTargetsForNoRunningGranolaRequestsLaunch(t *testing.T) {
	fetchCalled := false
	_, shouldLaunch, err := targetsForProcesses(nil, func() ([]CDPTarget, error) {
		fetchCalled = true
		return nil, nil
	})
	if err != nil {
		t.Fatalf("targetsForProcesses() error = %v", err)
	}
	if !shouldLaunch {
		t.Fatal("targetsForProcesses() did not request a launch when Granola was not running")
	}
	if fetchCalled {
		t.Fatal("targetsForProcesses() queried CDP when no Granola process was running")
	}
}

func TestCallCDPReadTimesOut(t *testing.T) {
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		var request map[string]interface{}
		if err := conn.ReadJSON(&request); err != nil {
			return
		}
		_, _, _ = conn.ReadMessage()
	}))
	defer server.Close()

	wsURL := "ws://" + strings.TrimPrefix(server.URL, "http://")
	start := time.Now()
	_, err := (&CDPExtractor{}).callCDP(wsURL, map[string]interface{}{"id": 1}, 100*time.Millisecond)
	elapsed := time.Since(start)

	if err == nil || !strings.Contains(err.Error(), "ws read") {
		t.Fatalf("callCDP() error = %v, want websocket read timeout", err)
	}
	if elapsed > time.Second {
		t.Fatalf("callCDP() took %s, want it to honor the 100ms timeout", elapsed)
	}
}

func TestCallCDPIgnoresEventsBeforeResponse(t *testing.T) {
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		var request map[string]interface{}
		if err := conn.ReadJSON(&request); err != nil {
			return
		}
		if err := conn.WriteJSON(map[string]interface{}{
			"method": "Runtime.executionContextCreated",
			"params": map[string]interface{}{},
		}); err != nil {
			return
		}
		if err := conn.WriteJSON(map[string]interface{}{
			"id":     request["id"],
			"result": map[string]interface{}{"accepted": true},
		}); err != nil {
			return
		}
	}))
	defer server.Close()

	wsURL := "ws://" + strings.TrimPrefix(server.URL, "http://")
	response, err := (&CDPExtractor{}).callCDP(wsURL, map[string]interface{}{"id": 1}, time.Second)
	if err != nil {
		t.Fatalf("callCDP() error = %v", err)
	}
	if response["result"] == nil {
		t.Fatalf("callCDP() response = %v, want matching CDP response", response)
	}
}

package cdp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/granola-exporter/granola-exporter/internal/api"
)

const (
	debugPort           = 9222
	cdpRequestTimeout   = 10 * time.Second
	debugStartupTimeout = time.Minute
	pageReadyTimeout    = time.Minute
	sessionTimeout      = 5 * time.Minute
)

type CDPTarget struct {
	ID             string `json:"id"`
	Type           string `json:"type"`
	Title          string `json:"title"`
	URL            string `json:"url"`
	WebSocketDebug string `json:"webSocketDebuggerUrl"`
}

type CDPExtractor struct {
	granolaPath string
}

func NewCDPExtractor(granolaPath string) *CDPExtractor {
	return &CDPExtractor{granolaPath: granolaPath}
}

func (c *CDPExtractor) findGranolaProcesses() ([]int, error) {
	cmd := exec.Command("powershell", "-NoProfile", "-Command",
		"$processes = Get-Process Granola -ErrorAction SilentlyContinue; "+
			"if ($processes) { $processes | Select-Object -ExpandProperty Id }; exit 0")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list Granola processes: %w", err)
	}
	var pids []int
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			var pid int
			fmt.Sscanf(line, "%d", &pid)
			if pid > 0 {
				pids = append(pids, pid)
			}
		}
	}
	return pids, nil
}

func targetsForProcesses(pids []int, fetchTargets func() ([]CDPTarget, error)) ([]CDPTarget, bool, error) {
	if len(pids) == 0 {
		return nil, true, nil
	}

	targets, err := fetchTargets()
	if err != nil {
		return nil, false, fmt.Errorf("Granola is already running without an available CDP endpoint; refusing to close or relaunch it: %w", err)
	}
	if len(targets) == 0 {
		return nil, false, fmt.Errorf("Granola is already running without remote debugging enabled; close it and rerun to allow CDP token extraction")
	}
	return targets, false, nil
}

func (c *CDPExtractor) launchGranolaWithDebug() error {
	cmd := exec.Command(c.granolaPath,
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
	)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch: %w", err)
	}

	return nil
}

func (c *CDPExtractor) fetchTargets() ([]CDPTarget, error) {
	client := http.Client{Timeout: cdpRequestTimeout}
	resp, err := client.Get(fmt.Sprintf("http://localhost:%d/json", debugPort))
	if err != nil {
		return nil, fmt.Errorf("http get: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var targets []CDPTarget
	if err := json.Unmarshal(body, &targets); err != nil {
		return nil, fmt.Errorf("unmarshal: %w", err)
	}
	return targets, nil
}

func (c *CDPExtractor) findGranolaTarget(targets []CDPTarget) *CDPTarget {
	for _, t := range targets {
		if t.Type == "page" {
			return &t
		}
	}
	return nil
}

func (c *CDPExtractor) callCDP(wsURL string, req map[string]interface{}, timeout time.Duration) (map[string]interface{}, error) {
	dialer := websocket.Dialer{HandshakeTimeout: timeout}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("websocket dial: %w", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(timeout)
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return nil, fmt.Errorf("set websocket write deadline: %w", err)
	}
	if err := conn.WriteJSON(req); err != nil {
		return nil, fmt.Errorf("ws write: %w", err)
	}

	if err := conn.SetReadDeadline(deadline); err != nil {
		return nil, fmt.Errorf("set websocket read deadline: %w", err)
	}
	requestID, hasRequestID := req["id"]
	if !hasRequestID {
		return nil, fmt.Errorf("CDP request has no id")
	}

	for {
		var resp map[string]interface{}
		if err := conn.ReadJSON(&resp); err != nil {
			return nil, fmt.Errorf("ws read: %w", err)
		}
		responseID, ok := resp["id"]
		if !ok || fmt.Sprint(responseID) != fmt.Sprint(requestID) {
			continue
		}

		if errVal, ok := resp["error"]; ok {
			return nil, fmt.Errorf("CDP error: %v", errVal)
		}
		return resp, nil
	}
}

func (c *CDPExtractor) evaluate(wsURL, js string, awaitPromise bool) (interface{}, error) {
	params := map[string]interface{}{
		"expression":                  js,
		"returnByValue":               true,
		"includeCommandLineAPI":       true,
		"allowUnsafeEvalBlockedByCSP": true,
		"userGesture":                 true,
	}
	if awaitPromise {
		params["awaitPromise"] = true
	}
	resp, err := c.callCDP(wsURL, map[string]interface{}{
		"id":     1,
		"method": "Runtime.evaluate",
		"params": params,
	}, cdpRequestTimeout)
	if err != nil {
		return nil, fmt.Errorf("callCDP: %w", err)
	}

	result, _ := resp["result"].(map[string]interface{})
	if result == nil {
		return nil, nil
	}
	if resultVal, ok := result["result"]; ok {
		if resMap, ok := resultVal.(map[string]interface{}); ok {
			return resMap["value"], nil
		}
	}

	return nil, fmt.Errorf("evaluate: unexpected result: %v", result)
}

func (c *CDPExtractor) FetchToken() (string, error) {
	pids, err := c.findGranolaProcesses()
	if err != nil {
		return "", err
	}

	targets, shouldLaunch, err := targetsForProcesses(pids, c.fetchTargets)
	if err != nil {
		return "", err
	}
	if shouldLaunch {
		if err := c.launchGranolaWithDebug(); err != nil {
			return "", fmt.Errorf("launch: %w", err)
		}

		startupDeadline := time.Now().Add(debugStartupTimeout)
		for time.Now().Before(startupDeadline) {
			targets, err = c.fetchTargets()
			if err == nil && len(targets) > 0 {
				break
			}
			time.Sleep(2 * time.Second)
		}
		if len(targets) == 0 {
			if err != nil {
				return "", fmt.Errorf("could not connect to debug targets: %w", err)
			}
			return "", fmt.Errorf("no debug targets became available within %s", debugStartupTimeout)
		}
	}

	target := c.findGranolaTarget(targets)
	if target == nil {
		return "", fmt.Errorf("no page target found")
	}

	pageReadyDeadline := time.Now().Add(pageReadyTimeout)
	for time.Now().Before(pageReadyDeadline) {
		val, err := c.evaluate(target.WebSocketDebug, "(document.body.innerText || '').length", false)
		if err == nil {
			if l, ok := val.(float64); ok && l > 200 {
				break
			}
		}
		time.Sleep(2 * time.Second)
	}

	fmt.Println("  Waiting for session...")
	sessionDeadline := time.Now().Add(sessionTimeout)
	printedNotSignedIn := false
	for time.Now().Before(sessionDeadline) {
		val, err := c.evaluate(target.WebSocketDebug, `window.electron.ipcInvoke('get-session')`, true)
		if err != nil {
			time.Sleep(3 * time.Second)
			continue
		}

		session, ok := val.(map[string]interface{})
		if !ok {
			time.Sleep(3 * time.Second)
			continue
		}

		accessToken, _ := session["access_token"].(string)
		if accessToken != "" {
			var userName, userEmail string
			switch u := session["user"].(type) {
			case map[string]interface{}:
				userName, _ = u["name"].(string)
				userEmail, _ = u["email"].(string)
			case string:
				var userObj map[string]interface{}
				if err := json.Unmarshal([]byte(u), &userObj); err == nil {
					userName, _ = userObj["name"].(string)
					userEmail, _ = userObj["email"].(string)
				}
			}
			if userEmail != "" {
				fmt.Printf("  CDP token: user=%s email=%s\n", userName, userEmail)
			}

			if clientID := api.ExtractClientID(accessToken); clientID != "" {
				fmt.Printf("  Client ID: %s\n", clientID)
			}

			return accessToken, nil
		}

		if !printedNotSignedIn {
			fmt.Println("  Not signed in. Sign in through the Granola window — I'll wait...")
			printedNotSignedIn = true
		}
		time.Sleep(3 * time.Second)
	}

	return "", fmt.Errorf("timed out waiting for session after %s", sessionTimeout)
}

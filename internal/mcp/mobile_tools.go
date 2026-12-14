package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const mobileUsePluginID = "mycode-device-mirror"

const mobileMCPInstructions = `MyCode Mobile Use tools (mobile_*) drive local Android devices/emulators and iOS Simulators directly through MyCode's pure-Go Device Mirror plugin.

1. Call mobile_list_devices first and pass the chosen device id to subsequent mobile_* calls (omitting device targets the first online device).
2. Prefer mobile_list_elements over screenshots: it returns a compact one-line-per-element accessibility tree with @ref IDs (e.g. "@e5") and coordinates. Tap/double-tap/long-press/drag by ref whenever available.
3. Fall back to mobile_take_screenshot for visual verification or elements missing from the hierarchy; follow the returned coordinate mapping formula when converting image pixels to tap coordinates.
4. Group known multi-step flows (tap, type, delay, tap) into mobile_batch_commands with list_elements_at_end=true to save round-trips.`

var mobileToolRPCMap = map[string]struct {
	method   string
	mutating bool
}{
	"mobile_list_devices":       {method: "mobile.devices", mutating: false},
	"mobile_get_screen_size":    {method: "mobile.screen_size", mutating: false},
	"mobile_list_elements":      {method: "mobile.elements", mutating: false},
	"mobile_take_screenshot":    {method: "mobile.screenshot", mutating: false},
	"mobile_tap":                {method: "mobile.tap", mutating: true},
	"mobile_double_tap":         {method: "mobile.double_tap", mutating: true},
	"mobile_long_press":         {method: "mobile.long_press", mutating: true},
	"mobile_swipe":              {method: "mobile.swipe", mutating: true},
	"mobile_drag":               {method: "mobile.drag", mutating: true},
	"mobile_type_text":          {method: "mobile.type", mutating: true},
	"mobile_fill_text":          {method: "mobile.fill", mutating: true},
	"mobile_press_button":       {method: "mobile.button", mutating: true},
	"mobile_list_apps":          {method: "mobile.apps", mutating: false},
	"mobile_get_foreground_app": {method: "mobile.foreground_app", mutating: false},
	"mobile_launch_app":         {method: "mobile.launch_app", mutating: true},
	"mobile_terminate_app":      {method: "mobile.terminate_app", mutating: true},
	"mobile_clear_app_data":     {method: "mobile.clear_app_data", mutating: true},
	"mobile_install_app":        {method: "mobile.install_app", mutating: true},
	"mobile_uninstall_app":      {method: "mobile.uninstall_app", mutating: true},
	"mobile_open_url":           {method: "mobile.open_url", mutating: true},
	"mobile_orientation":        {method: "mobile.orientation", mutating: false}, // mutating only when orientation arg is provided
	"mobile_get_logs":           {method: "mobile.logs", mutating: false},
	"mobile_batch_commands":     {method: "mobile.batch", mutating: true},
}

func deviceProp() map[string]any {
	return map[string]any{
		"type":        "string",
		"description": "Device ID from mobile_list_devices (optional; defaults to the first online device)",
	}
}

func mobileToolDefinitions() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "mobile_list_devices",
			Description: "List available local Android devices/emulators and iOS Simulators managed by MyCode Mobile Use.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"include_offline": map[string]any{"type": "boolean", "description": "Include stopped simulators/AVDs and offline devices (default false)"},
				},
			},
		},
		{
			Name:        "mobile_get_screen_size",
			Description: "Get the logical/physical screen dimensions and density scale of a mobile device.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": deviceProp(),
				},
			},
		},
		{
			Name:        "mobile_list_elements",
			Description: "Dump the native accessibility UI hierarchy with @ref element IDs (e.g. @e5), labels, text, and bounds. Prefer this over screenshots for reading screen state and targeting taps.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": deviceProp(),
					"format": map[string]any{"type": "string", "enum": []string{"text", "json", "raw"}, "description": "Output format: text (default, compact ~5x smaller), json, or raw"},
				},
			},
		},
		{
			Name:        "mobile_take_screenshot",
			Description: "Capture a screenshot of the mobile device (scaled JPEG by default) along with an exact coordinate mapping hint for vision-based tapping. Supports optional clip region.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device":   deviceProp(),
					"format":   map[string]any{"type": "string", "enum": []string{"jpeg", "png"}, "description": "Image encoding (default jpeg)"},
					"quality":  map[string]any{"type": "integer", "description": "JPEG quality 1-100 (default 75)"},
					"max_size": map[string]any{"type": "integer", "description": "Maximum width/height in pixels preserving aspect ratio (default 1024)"},
					"scale":    map[string]any{"type": "number", "description": "Scale factor 0.0-1.0 (used only when max_size is omitted)"},
					"clip": map[string]any{
						"type":        "object",
						"description": "Optional screen-coordinate crop region applied before scaling",
						"properties": map[string]any{
							"x":      map[string]any{"type": "integer"},
							"y":      map[string]any{"type": "integer"},
							"width":  map[string]any{"type": "integer"},
							"height": map[string]any{"type": "integer"},
						},
					},
				},
			},
		},
		{
			Name:        "mobile_tap",
			Description: "Tap on the mobile screen by element ref (e.g. \"@e5\" from mobile_list_elements) or by x,y screen coordinates.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": deviceProp(),
					"ref":    map[string]any{"type": "string", "description": "Element ref from mobile_list_elements (takes precedence over x,y)"},
					"x":      map[string]any{"type": "integer", "description": "X coordinate in screen pixels"},
					"y":      map[string]any{"type": "integer", "description": "Y coordinate in screen pixels"},
				},
			},
		},
		{
			Name:        "mobile_double_tap",
			Description: "Double-tap on the mobile screen by element ref (e.g. \"@e5\") or by x,y screen coordinates.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": deviceProp(),
					"ref":    map[string]any{"type": "string", "description": "Element ref from mobile_list_elements"},
					"x":      map[string]any{"type": "integer"},
					"y":      map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "mobile_long_press",
			Description: "Long-press on the mobile screen by element ref or x,y coordinates for duration_ms milliseconds.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device":      deviceProp(),
					"ref":         map[string]any{"type": "string", "description": "Element ref from mobile_list_elements"},
					"x":           map[string]any{"type": "integer"},
					"y":           map[string]any{"type": "integer"},
					"duration_ms": map[string]any{"type": "integer", "description": "Long press duration in ms (default 500)"},
				},
			},
		},
		{
			Name:        "mobile_swipe",
			Description: "Swipe on the mobile screen by direction (up, down, left, right) optionally from x,y, or explicitly from x1,y1 to x2,y2.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device":      deviceProp(),
					"direction":   map[string]any{"type": "string", "enum": []string{"up", "down", "left", "right"}},
					"x":           map[string]any{"type": "integer", "description": "Optional start X when using direction"},
					"y":           map[string]any{"type": "integer", "description": "Optional start Y when using direction"},
					"distance":    map[string]any{"type": "integer", "description": "Swipe distance in pixels"},
					"x1":          map[string]any{"type": "integer"},
					"y1":          map[string]any{"type": "integer"},
					"x2":          map[string]any{"type": "integer"},
					"y2":          map[string]any{"type": "integer"},
					"duration_ms": map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "mobile_drag",
			Description: "Drag one finger from a start point/ref to an end point/ref (e.g. moving a slider or reordering a list).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device":   deviceProp(),
					"from_ref": map[string]any{"type": "string", "description": "Start element ref (e.g. \"@e3\")"},
					"to_ref":   map[string]any{"type": "string", "description": "End element ref (e.g. \"@e7\")"},
					"x1":       map[string]any{"type": "integer"},
					"y1":       map[string]any{"type": "integer"},
					"x2":       map[string]any{"type": "integer"},
					"y2":       map[string]any{"type": "integer"},
					"hold_ms":  map[string]any{"type": "integer", "description": "Optional hold time before moving in ms"},
				},
			},
		},
		{
			Name:        "mobile_type_text",
			Description: "Type text into the currently focused input field on the mobile device, with optional Enter submit.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"text"},
				"properties": map[string]any{
					"device": deviceProp(),
					"text":   map[string]any{"type": "string", "description": "Text to type"},
					"submit": map[string]any{"type": "boolean", "description": "Press ENTER after typing (default false)"},
				},
			},
		},
		{
			Name:        "mobile_fill_text",
			Description: "Clear and replace the text of the currently focused input field. Pass an empty string to clear it.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"text"},
				"properties": map[string]any{
					"device": deviceProp(),
					"text":   map[string]any{"type": "string", "description": "Replacement text (empty string clears the field)"},
				},
			},
		},
		{
			Name:        "mobile_press_button",
			Description: "Press a hardware or system button (Android: HOME, BACK, ENTER, BACKSPACE, APP_SWITCH, POWER, VOLUME_UP, VOLUME_DOWN, DPAD_*; iOS: HOME, LOCK, ENTER, BACKSPACE).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"button"},
				"properties": map[string]any{
					"device": deviceProp(),
					"button": map[string]any{"type": "string", "description": "Upper-case button name (e.g. HOME, BACK, ENTER)"},
				},
			},
		},
		{
			Name:        "mobile_list_apps",
			Description: "List installed apps (package names / bundle IDs) on the mobile device.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": deviceProp(),
				},
			},
		},
		{
			Name:        "mobile_get_foreground_app",
			Description: "Get the currently focused foreground app package/bundle ID and activity on the device.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": deviceProp(),
				},
			},
		},
		{
			Name:        "mobile_launch_app",
			Description: "Launch an installed app by package name (Android) or bundle ID (iOS), subject to MyCode Mobile Use app guardrails.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"package_name"},
				"properties": map[string]any{
					"device":       deviceProp(),
					"package_name": map[string]any{"type": "string", "description": "Android package name or iOS bundle ID"},
					"locale":       map[string]any{"type": "string", "description": "Optional BCP 47 locale tag"},
					"arguments":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional launch args (key=value extras on Android, process args on iOS)"},
				},
			},
		},
		{
			Name:        "mobile_terminate_app",
			Description: "Stop and terminate a running mobile app by package name or bundle ID.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"package_name"},
				"properties": map[string]any{
					"device":       deviceProp(),
					"package_name": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "mobile_clear_app_data",
			Description: "Clear an app's cached data and storage so it starts fresh (Android and iOS Simulator).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"package_name"},
				"properties": map[string]any{
					"device":       deviceProp(),
					"package_name": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "mobile_install_app",
			Description: "Install an app binary onto the device (.apk for Android; .app, .zip, or .ipa for iOS).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"path"},
				"properties": map[string]any{
					"device": deviceProp(),
					"path":   map[string]any{"type": "string", "description": "Local filesystem path to the app package"},
				},
			},
		},
		{
			Name:        "mobile_uninstall_app",
			Description: "Uninstall an app from the device by package name or bundle ID.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"package_name"},
				"properties": map[string]any{
					"device":       deviceProp(),
					"package_name": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "mobile_open_url",
			Description: "Open an http:// or https:// URL on the device (custom deep-link schemes require enabling Unsafe URL Schemes in Settings -> Mobile Use).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"url"},
				"properties": map[string]any{
					"device": deviceProp(),
					"url":    map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "mobile_orientation",
			Description: "Get the current screen orientation (omit orientation) or set it to portrait or landscape.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device":      deviceProp(),
					"orientation": map[string]any{"type": "string", "enum": []string{"portrait", "landscape"}},
				},
			},
		},
		{
			Name:        "mobile_get_logs",
			Description: "Fetch recent device logs (Android logcat or iOS Simulator unified log) with optional substring/key=value filters.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": deviceProp(),
					"limit":  map[string]any{"type": "integer", "description": "Maximum log lines to return (default 100, max 1000)"},
					"filter": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "ANDed include/exclude filters (e.g. [\"tag=MyApp\", \"level!=Verbose\"])"},
				},
			},
		},
		{
			Name:        "mobile_batch_commands",
			Description: "Run multiple mobile_* actions and optional delay steps sequentially in one round-trip, optionally returning updated UI elements at the end.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"steps"},
				"properties": map[string]any{
					"device": deviceProp(),
					"steps": map[string]any{
						"type":        "array",
						"description": "Ordered actions to run (e.g. {action: \"tap\", arguments: {ref: \"@e5\"}}, {action: \"delay\", arguments: {milliseconds: 500}})",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"action":    map[string]any{"type": "string"},
								"name":      map[string]any{"type": "string"},
								"arguments": map[string]any{"type": "object"},
							},
						},
					},
					"stop_on_error":        map[string]any{"type": "boolean", "description": "Abort on first error (default true)"},
					"list_elements_at_end": map[string]any{"type": "boolean", "description": "Dump compact UI elements after the last step (default false)"},
				},
			},
		},
	}
}

func (s *Server) dispatchMobileTool(ctx context.Context, name string, rawArgs json.RawMessage) toolCallResult {
	if !s.opts.WithMobile || s.opts.TasksOnly {
		return toolError(fmt.Sprintf("%s requires --with-mobile and is disabled when --tasks-only is active", name))
	}
	spec, ok := mobileToolRPCMap[name]
	if !ok {
		return toolError(fmt.Sprintf("unknown tool: %s", name))
	}
	rpcBackend, ok := s.backend.(PluginRPCBackend)
	if !ok || rpcBackend == nil {
		return toolError("mobile tools require a MyCode host backend supporting plugin RPC")
	}

	var params map[string]any
	if len(rawArgs) > 0 && strings.TrimSpace(string(rawArgs)) != "null" {
		if err := json.Unmarshal(rawArgs, &params); err != nil {
			return toolError("invalid arguments: " + err.Error())
		}
	}
	if params == nil {
		params = map[string]any{}
	}

	isMutating := spec.mutating
	if name == "mobile_orientation" {
		if orient, _ := params["orientation"].(string); strings.TrimSpace(orient) != "" {
			isMutating = true
		}
	}
	if isMutating && s.opts.AccessMode == "readonly" {
		return toolError(fmt.Sprintf("%s is disabled under readonly access mode", name))
	}

	raw, err := rpcBackend.CallPluginRPC(ctx, mobileUsePluginID, spec.method, params)
	if err != nil {
		return toolError(err.Error())
	}

	// Format multimodal and token-optimized payloads directly for LLMs.
	switch name {
	case "mobile_take_screenshot":
		var shot struct {
			MIMEType          string `json:"mime_type"`
			DataBase64        string `json:"data_base64"`
			CoordinateMapping string `json:"coordinate_mapping"`
		}
		if json.Unmarshal(raw, &shot) == nil && shot.DataBase64 != "" {
			var blocks []toolContent
			if strings.TrimSpace(shot.CoordinateMapping) != "" {
				blocks = append(blocks, toolContent{Type: "text", Text: shot.CoordinateMapping})
			}
			mime := shot.MIMEType
			if mime == "" {
				mime = "image/jpeg"
			}
			blocks = append(blocks, toolContent{
				Type:     "image",
				Data:     shot.DataBase64,
				MimeType: mime,
			})
			return toolCallResult{Content: blocks}
		}

	case "mobile_list_elements":
		var elResp struct {
			Format string `json:"format"`
			Text   string `json:"text"`
		}
		if json.Unmarshal(raw, &elResp) == nil && elResp.Format == "text" && elResp.Text != "" {
			return toolCallResult{Content: []toolContent{{Type: "text", Text: elResp.Text}}}
		}

	case "mobile_get_logs":
		var logResp struct {
			Count int    `json:"count"`
			Logs  string `json:"logs"`
		}
		if json.Unmarshal(raw, &logResp) == nil {
			if strings.TrimSpace(logResp.Logs) == "" {
				return toolCallResult{Content: []toolContent{{Type: "text", Text: "No matching log entries"}}}
			}
			return toolCallResult{Content: []toolContent{{Type: "text", Text: logResp.Logs}}}
		}
	}

	var decoded any
	if json.Unmarshal(raw, &decoded) == nil {
		return toolJSON(decoded)
	}
	return toolCallResult{Content: []toolContent{{Type: "text", Text: string(raw)}}}
}

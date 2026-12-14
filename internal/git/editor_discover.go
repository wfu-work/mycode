package git

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"mycode/internal/process"
)

// InstalledEditor describes a locally installed code editor or IDE discovered
// from macOS application bundles or system PATH.
type InstalledEditor struct {
	ID        string // Canonical stable identifier (e.g. "vscode", "goland", "antigravity", "finder", "custom")
	Name      string // Display name shown in the UI (e.g. "Visual Studio Code", "GoLand", "Finder")
	AppPath   string // Full .app bundle path on macOS (empty on CLI-only platforms)
	CLI       string // Optional CLI command name (e.g. "code", "cursor", "zed")
	BundleID  string // macOS CFBundleIdentifier when available
	IconPath  string // Resolved path to .icns / .png icon asset on disk
	PresetIdx int    // 0=VS Code, 1=Cursor, 2=Zed, 3=Custom, -1=other discovered editor
	IsFileMgr bool   // True for the OS file manager (Finder / File Explorer / Files)
}

// SystemFileManagerEditor returns the OS native folder-opening application
// (Finder on macOS with its real Finder.icns icon, Explorer on Windows, Files on Linux).
func SystemFileManagerEditor() InstalledEditor {
	switch runtime.GOOS {
	case "darwin":
		const finderApp = "/System/Library/CoreServices/Finder.app"
		return InstalledEditor{
			ID:        "finder",
			Name:      "Finder",
			AppPath:   finderApp,
			BundleID:  "com.apple.finder",
			IconPath:  resolveAppBundleIconPath(finderApp, "Finder", "Finder"),
			PresetIdx: -1,
			IsFileMgr: true,
		}
	case "windows":
		return InstalledEditor{
			ID:        "finder",
			Name:      "File Explorer",
			PresetIdx: -1,
			IsFileMgr: true,
		}
	default:
		return InstalledEditor{
			ID:        "finder",
			Name:      "Files",
			PresetIdx: -1,
			IsFileMgr: true,
		}
	}
}

type knownEditorSpec struct {
	ID        string
	Name      string
	BundleIDs []string
	AppNames  []string // Case-insensitive bundle base names without ".app"
	CLI       string
	PresetIdx int
	Order     int
}

var knownEditorCatalog = []knownEditorSpec{
	{ID: "vscode", Name: "Visual Studio Code", BundleIDs: []string{"com.microsoft.VSCode"}, AppNames: []string{"Visual Studio Code"}, CLI: "code", PresetIdx: 0, Order: 10},
	{ID: "cursor", Name: "Cursor", BundleIDs: []string{"com.todesktop.230313mzl4w4u92"}, AppNames: []string{"Cursor"}, CLI: "cursor", PresetIdx: 1, Order: 20},
	{ID: "zed", Name: "Zed", BundleIDs: []string{"dev.zed.Zed"}, AppNames: []string{"Zed"}, CLI: "zed", PresetIdx: 2, Order: 30},
	{ID: "antigravity", Name: "Antigravity", BundleIDs: []string{"com.google.antigravity"}, AppNames: []string{"Antigravity"}, CLI: "agy", PresetIdx: -1, Order: 40},
	{ID: "windsurf", Name: "Windsurf", BundleIDs: []string{"com.exafunction.windsurf"}, AppNames: []string{"Windsurf"}, CLI: "windsurf", PresetIdx: -1, Order: 50},
	{ID: "trae", Name: "Trae", BundleIDs: []string{"com.trae.app", "com.trae.cn"}, AppNames: []string{"Trae", "Trae CN"}, CLI: "trae", PresetIdx: -1, Order: 55},
	{ID: "kiro", Name: "Kiro", BundleIDs: []string{"dev.kiro.desktop"}, AppNames: []string{"Kiro"}, CLI: "kiro", PresetIdx: -1, Order: 58},
	{ID: "codebuddy", Name: "CodeBuddy", BundleIDs: []string{"com.tencent.codebuddy"}, AppNames: []string{"CodeBuddy"}, CLI: "codebuddy", PresetIdx: -1, Order: 60},
	{ID: "vscode-insiders", Name: "VS Code Insiders", BundleIDs: []string{"com.microsoft.VSCodeInsiders"}, AppNames: []string{"Visual Studio Code - Insiders"}, CLI: "code-insiders", PresetIdx: -1, Order: 65},
	{ID: "vscodium", Name: "VSCodium", BundleIDs: []string{"com.vscodium"}, AppNames: []string{"VSCodium"}, CLI: "codium", PresetIdx: -1, Order: 68},
	{ID: "void", Name: "Void", BundleIDs: []string{"com.voideditor.code"}, AppNames: []string{"Void"}, CLI: "void", PresetIdx: -1, Order: 70},
	{ID: "positron", Name: "Positron", BundleIDs: []string{"com.posit.positron"}, AppNames: []string{"Positron"}, CLI: "positron", PresetIdx: -1, Order: 72},
	{ID: "goland", Name: "GoLand", BundleIDs: []string{"com.jetbrains.goland"}, AppNames: []string{"GoLand"}, CLI: "goland", PresetIdx: -1, Order: 100},
	{ID: "idea", Name: "IntelliJ IDEA", BundleIDs: []string{"com.jetbrains.intellij", "com.jetbrains.intellij.ce"}, AppNames: []string{"IntelliJ IDEA", "IntelliJ IDEA CE", "IntelliJ IDEA Ultimate"}, CLI: "idea", PresetIdx: -1, Order: 110},
	{ID: "pycharm", Name: "PyCharm", BundleIDs: []string{"com.jetbrains.pycharm", "com.jetbrains.pycharm.ce"}, AppNames: []string{"PyCharm", "PyCharm CE", "PyCharm Professional"}, CLI: "pycharm", PresetIdx: -1, Order: 120},
	{ID: "webstorm", Name: "WebStorm", BundleIDs: []string{"com.jetbrains.WebStorm"}, AppNames: []string{"WebStorm"}, CLI: "webstorm", PresetIdx: -1, Order: 130},
	{ID: "rustrover", Name: "RustRover", BundleIDs: []string{"com.jetbrains.rustrover"}, AppNames: []string{"RustRover"}, CLI: "rustrover", PresetIdx: -1, Order: 140},
	{ID: "clion", Name: "CLion", BundleIDs: []string{"com.jetbrains.CLion"}, AppNames: []string{"CLion"}, CLI: "clion", PresetIdx: -1, Order: 150},
	{ID: "phpstorm", Name: "PhpStorm", BundleIDs: []string{"com.jetbrains.PhpStorm"}, AppNames: []string{"PhpStorm"}, CLI: "phpstorm", PresetIdx: -1, Order: 160},
	{ID: "rider", Name: "Rider", BundleIDs: []string{"com.jetbrains.rider"}, AppNames: []string{"Rider"}, CLI: "rider", PresetIdx: -1, Order: 170},
	{ID: "datagrip", Name: "DataGrip", BundleIDs: []string{"com.jetbrains.datagrip"}, AppNames: []string{"DataGrip"}, CLI: "datagrip", PresetIdx: -1, Order: 180},
	{ID: "rubymine", Name: "RubyMine", BundleIDs: []string{"com.jetbrains.rubymine"}, AppNames: []string{"RubyMine"}, CLI: "rubymine", PresetIdx: -1, Order: 190},
	{ID: "fleet", Name: "Fleet", BundleIDs: []string{"com.jetbrains.fleet"}, AppNames: []string{"Fleet"}, CLI: "fleet", PresetIdx: -1, Order: 195},
	{ID: "android-studio", Name: "Android Studio", BundleIDs: []string{"com.google.android.studio"}, AppNames: []string{"Android Studio"}, CLI: "studio", PresetIdx: -1, Order: 200},
	{ID: "xcode", Name: "Xcode", BundleIDs: []string{"com.apple.dt.Xcode"}, AppNames: []string{"Xcode"}, PresetIdx: -1, Order: 210},
	{ID: "deveco", Name: "DevEco Studio", BundleIDs: []string{"com.huawei.deveco.studio"}, AppNames: []string{"DevEco-Studio", "DevEco Studio"}, PresetIdx: -1, Order: 220},
	{ID: "hbuilderx", Name: "HBuilderX", BundleIDs: []string{"io.dcloud.HBuilderX"}, AppNames: []string{"HBuilderX"}, PresetIdx: -1, Order: 225},
	{ID: "sublime", Name: "Sublime Text", BundleIDs: []string{"com.sublimetext.4", "com.sublimetext.3"}, AppNames: []string{"Sublime Text"}, CLI: "subl", PresetIdx: -1, Order: 240},
	{ID: "nova", Name: "Nova", BundleIDs: []string{"com.panic.Nova"}, AppNames: []string{"Nova"}, CLI: "nova", PresetIdx: -1, Order: 250},
	{ID: "coteditor", Name: "CotEditor", BundleIDs: []string{"com.coteditor.CotEditor"}, AppNames: []string{"CotEditor"}, CLI: "cot", PresetIdx: -1, Order: 260},
	{ID: "bbedit", Name: "BBEdit", BundleIDs: []string{"com.barebones.bbedit"}, AppNames: []string{"BBEdit"}, CLI: "bbedit", PresetIdx: -1, Order: 270},
	{ID: "textmate", Name: "TextMate", BundleIDs: []string{"com.macromates.TextMate"}, AppNames: []string{"TextMate"}, CLI: "mate", PresetIdx: -1, Order: 280},
	{ID: "codeedit", Name: "CodeEdit", BundleIDs: []string{"app.codeedit.CodeEdit"}, AppNames: []string{"CodeEdit"}, PresetIdx: -1, Order: 290},
	{ID: "lapce", Name: "Lapce", BundleIDs: []string{"io.lapce"}, AppNames: []string{"Lapce"}, PresetIdx: -1, Order: 300},
	{ID: "neovide", Name: "Neovide", BundleIDs: []string{"com.neovide.neovide"}, AppNames: []string{"Neovide"}, CLI: "neovide", PresetIdx: -1, Order: 310},
	{ID: "macvim", Name: "MacVim", BundleIDs: []string{"org.vim.MacVim"}, AppNames: []string{"MacVim"}, CLI: "mvim", PresetIdx: -1, Order: 320},
	{ID: "emacs", Name: "Emacs", BundleIDs: []string{"org.gnu.Emacs"}, AppNames: []string{"Emacs"}, PresetIdx: -1, Order: 330},
	{ID: "eclipse", Name: "Eclipse", BundleIDs: []string{"org.eclipse.platform.ide"}, AppNames: []string{"Eclipse"}, PresetIdx: -1, Order: 340},
}

// DefaultEditorIDForPreset maps Settings ExternalEditor index to canonical editor ID.
func DefaultEditorIDForPreset(editorIdx int) string {
	switch editorIdx {
	case 1:
		return "cursor"
	case 2:
		return "zed"
	case 3:
		return "custom"
	default:
		return "vscode"
	}
}

// PresetNameForEditor returns a friendly fallback name for a Settings ExternalEditor index.
func PresetNameForEditor(editorIdx int, customCmd string) string {
	switch editorIdx {
	case 1:
		return "Cursor"
	case 2:
		return "Zed"
	case 3:
		if toks := splitCommandLine(strings.TrimSpace(customCmd)); len(toks) > 0 {
			base := filepath.Base(expandHome(toks[0]))
			if base != "" && base != "." && base != string(filepath.Separator) {
				return base
			}
		}
		return "Custom"
	default:
		return "Visual Studio Code"
	}
}

// DiscoverInstalledEditors scans the local machine for installed code editors
// and IDEs, returning them sorted in natural priority order with real icon paths.
func DiscoverInstalledEditors() []InstalledEditor {
	if runtime.GOOS == "darwin" {
		dirs := []string{"/Applications"}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dirs = append(dirs,
				filepath.Join(home, "Applications"),
				filepath.Join(home, "Applications", "JetBrains Toolbox"),
			)
		}
		return discoverEditorsInMacAppDirs(dirs)
	}
	return discoverEditorsFromPATH()
}

type discoveredEntry struct {
	editor InstalledEditor
	order  int
}

func discoverEditorsInMacAppDirs(dirs []string) []InstalledEditor {
	byBundleID := make(map[string]knownEditorSpec, len(knownEditorCatalog))
	byAppName := make(map[string]knownEditorSpec, len(knownEditorCatalog))
	for _, sp := range knownEditorCatalog {
		for _, bid := range sp.BundleIDs {
			byBundleID[strings.ToLower(bid)] = sp
		}
		for _, an := range sp.AppNames {
			byAppName[strings.ToLower(an)] = sp
		}
	}

	seenID := make(map[string]bool)
	var found []discoveredEntry

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			if !strings.HasSuffix(strings.ToLower(name), ".app") {
				continue
			}
			appPath := filepath.Join(dir, name)
			baseName := strings.TrimSuffix(name, filepath.Ext(name))
			lowBase := strings.ToLower(strings.TrimSpace(baseName))
			// Never include MyCode itself as an external editor.
			if lowBase == "mycode" || lowBase == "mycode server" {
				continue
			}

			// Fast pre-check by app name before reading Info.plist for unrelated apps.
			spec, matchedByName := byAppName[lowBase]
			if !matchedByName {
				// Also allow versioned JetBrains/Xcode bundle names like "GoLand 2025.1.app"
				for k, sp := range byAppName {
					if strings.HasPrefix(lowBase, k+" ") {
						spec = sp
						matchedByName = true
						break
					}
				}
			}

			plistInfo := readAppBundleInfo(appPath, matchedByName)
			specMatched := matchedByName
			if plistInfo.BundleID != "" {
				if sp, ok := byBundleID[strings.ToLower(plistInfo.BundleID)]; ok {
					spec = sp
					specMatched = true
				}
			}

			// Dynamic catch-all for any additional JetBrains IDE bundle.
			if !specMatched && strings.HasPrefix(strings.ToLower(plistInfo.BundleID), "com.jetbrains.") &&
				!strings.EqualFold(plistInfo.BundleID, "com.jetbrains.toolbox") {
				disp := plistInfo.DisplayName
				if disp == "" {
					disp = baseName
				}
				spec = knownEditorSpec{
					ID:        strings.ToLower(plistInfo.BundleID),
					Name:      disp,
					PresetIdx: -1,
					Order:     198,
				}
				specMatched = true
			}

			if !specMatched {
				continue
			}

			id := spec.ID
			if seenID[id] {
				continue
			}
			seenID[id] = true

			displayName := spec.Name
			if displayName == "" {
				if plistInfo.DisplayName != "" {
					displayName = plistInfo.DisplayName
				} else {
					displayName = baseName
				}
			}
			iconPath := resolveAppBundleIconPath(appPath, plistInfo.IconFile, baseName)
			found = append(found, discoveredEntry{
				editor: InstalledEditor{
					ID:        id,
					Name:      displayName,
					AppPath:   appPath,
					CLI:       spec.CLI,
					BundleID:  plistInfo.BundleID,
					IconPath:  iconPath,
					PresetIdx: spec.PresetIdx,
				},
				order: spec.Order,
			})
		}
	}

	sort.Slice(found, func(i, j int) bool {
		if found[i].order != found[j].order {
			return found[i].order < found[j].order
		}
		return strings.ToLower(found[i].editor.Name) < strings.ToLower(found[j].editor.Name)
	})
	out := make([]InstalledEditor, len(found))
	for i := range found {
		out[i] = found[i].editor
	}
	return out
}

func discoverEditorsFromPATH() []InstalledEditor {
	var out []InstalledEditor
	for _, sp := range knownEditorCatalog {
		if sp.CLI == "" {
			continue
		}
		if _, err := exec.LookPath(sp.CLI); err == nil {
			out = append(out, InstalledEditor{
				ID:        sp.ID,
				Name:      sp.Name,
				CLI:       sp.CLI,
				PresetIdx: sp.PresetIdx,
			})
			continue
		}
		if runtime.GOOS == "windows" {
			for _, ext := range []string{".cmd", ".exe"} {
				if _, err := exec.LookPath(sp.CLI + ext); err == nil {
					out = append(out, InstalledEditor{
						ID:        sp.ID,
						Name:      sp.Name,
						CLI:       sp.CLI,
						PresetIdx: sp.PresetIdx,
					})
					break
				}
			}
		}
	}
	return out
}

// OpenInInstalledEditor launches the given discovered editor on path.
func OpenInInstalledEditor(ed InstalledEditor, customCmd, path string) error {
	return OpenFileInInstalledEditor(ed, customCmd, path, 0, 0)
}

// OpenFileInInstalledEditor launches the given discovered editor on path,
// jumping directly to line/col when line > 0 and supported by the editor CLI.
func OpenFileInInstalledEditor(ed InstalledEditor, customCmd, path string, line, col int) error {
	target := expandHome(strings.TrimSpace(path))
	if target == "" {
		return errors.New("workspace path is empty")
	}
	if ed.ID == "custom" || ed.PresetIdx == 3 {
		return openWithCustomEditorCommand(customCmd, target, line, col)
	}
	if ed.ID == "finder" || ed.IsFileMgr {
		return openInSystemFileManager(target)
	}
	if line > 0 && ed.CLI != "" {
		loc := fmt.Sprintf("%s:%d", target, line)
		if col > 0 {
			loc = fmt.Sprintf("%s:%d:%d", target, line, col)
		}
		var args []string
		switch ed.ID {
		case "zed", "sublime":
			args = []string{loc}
		case "vscode", "vscode-insiders", "cursor", "antigravity", "windsurf", "trae", "kiro", "codebuddy", "vscodium", "void", "positron":
			args = []string{"--goto", loc}
		default:
			args = []string{target}
		}
		if bin, err := exec.LookPath(ed.CLI); err == nil {
			cmd := exec.Command(bin, args...)
			process.HideConsoleWindow(cmd)
			return cmd.Start()
		}
	}
	if runtime.GOOS == "darwin" && strings.TrimSpace(ed.AppPath) != "" {
		return exec.Command("open", "-a", ed.AppPath, target).Start()
	}
	if ed.CLI != "" {
		if bin, err := exec.LookPath(ed.CLI); err == nil {
			cmd := exec.Command(bin, target)
			process.HideConsoleWindow(cmd)
			return cmd.Start()
		}
		if runtime.GOOS == "windows" {
			for _, ext := range []string{".cmd", ".exe"} {
				if bin, err := exec.LookPath(ed.CLI + ext); err == nil {
					cmd := exec.Command(bin, target)
					process.HideConsoleWindow(cmd)
					return cmd.Start()
				}
			}
		}
	}
	if ed.PresetIdx >= 0 {
		return OpenFileInEditorWithCommand(ed.PresetIdx, customCmd, target, line, col)
	}
	if runtime.GOOS == "darwin" && ed.Name != "" {
		return exec.Command("open", "-a", ed.Name, target).Start()
	}
	return fmt.Errorf("editor %q is unavailable", ed.Name)
}

func openInSystemFileManager(target string) error {
	switch runtime.GOOS {
	case "darwin":
		if st, err := os.Stat(target); err == nil && !st.IsDir() {
			return exec.Command("open", "-R", target).Start()
		}
		return exec.Command("open", target).Start()
	case "windows":
		cmd := exec.Command("explorer.exe", target)
		process.HideConsoleWindow(cmd)
		return cmd.Start()
	default:
		return exec.Command("xdg-open", target).Start()
	}
}

type appBundlePlistInfo struct {
	BundleID    string
	DisplayName string
	IconFile    string
}

func readAppBundleInfo(appPath string, allowBinaryConvert bool) appBundlePlistInfo {
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	data, err := os.ReadFile(plistPath)
	if err != nil || len(data) == 0 {
		return appBundlePlistInfo{}
	}
	if bytes.HasPrefix(data, []byte("bplist")) {
		if !allowBinaryConvert || runtime.GOOS != "darwin" {
			return appBundlePlistInfo{}
		}
		out, err := exec.Command("plutil", "-convert", "xml1", "-o", "-", plistPath).Output()
		if err != nil || len(out) == 0 {
			return appBundlePlistInfo{}
		}
		data = out
	}
	return parseInfoPlistXML(data)
}

// parseInfoPlistXML extracts top-level string values for CFBundleIdentifier,
// CFBundleDisplayName, CFBundleName, and CFBundleIconFile from an XML plist.
func parseInfoPlistXML(data []byte) appBundlePlistInfo {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var (
		info       appBundlePlistInfo
		bundleName string
		dictDepth  int
		currentKey string
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "dict":
				dictDepth++
			case "key":
				if dictDepth == 1 {
					var k string
					if dec.DecodeElement(&k, &t) == nil {
						currentKey = strings.TrimSpace(k)
					}
				}
			case "string":
				if dictDepth == 1 && currentKey != "" {
					var val string
					if dec.DecodeElement(&val, &t) == nil {
						val = strings.TrimSpace(val)
						switch currentKey {
						case "CFBundleIdentifier":
							info.BundleID = val
						case "CFBundleDisplayName":
							info.DisplayName = val
						case "CFBundleName":
							bundleName = val
						case "CFBundleIconFile":
							info.IconFile = val
						}
					}
					currentKey = ""
				}
			default:
				if dictDepth == 1 && currentKey != "" {
					currentKey = ""
				}
			}
		case xml.EndElement:
			if t.Name.Local == "dict" && dictDepth > 0 {
				dictDepth--
			}
		}
	}
	if info.DisplayName == "" {
		info.DisplayName = bundleName
	}
	return info
}

func resolveAppBundleIconPath(appPath, iconFile, appBaseName string) string {
	resDir := filepath.Join(appPath, "Contents", "Resources")
	candidates := make([]string, 0, 6)
	if iconFile = strings.TrimSpace(iconFile); iconFile != "" {
		candidates = append(candidates, iconFile)
		if !strings.HasSuffix(strings.ToLower(iconFile), ".icns") && !strings.HasSuffix(strings.ToLower(iconFile), ".png") {
			candidates = append(candidates, iconFile+".icns")
		}
	}
	if appBaseName != "" {
		candidates = append(candidates, appBaseName+".icns")
	}
	candidates = append(candidates, "AppIcon.icns", "icon.icns", "app.icns")
	for _, cand := range candidates {
		full := filepath.Join(resDir, cand)
		if st, err := os.Stat(full); err == nil && !st.IsDir() && st.Size() > 0 {
			return full
		}
	}
	return ""
}

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// ExtractAppIconPNG returns crisp PNG bytes for a discovered editor's icon path.
// On macOS .icns bundles, embedded Retina PNG chunks are extracted directly in
// pure Go with zero subprocess overhead; legacy non-PNG .icns files fall back to sips.
func ExtractAppIconPNG(iconPath string) ([]byte, error) {
	iconPath = strings.TrimSpace(iconPath)
	if iconPath == "" {
		return nil, errors.New("empty icon path")
	}
	ext := strings.ToLower(filepath.Ext(iconPath))
	if ext == ".png" || ext == ".jpg" || ext == ".jpeg" {
		return os.ReadFile(iconPath)
	}
	data, err := os.ReadFile(iconPath)
	if err != nil {
		return nil, err
	}
	if ext == ".icns" {
		if pngData, perr := ExtractICNSPNG(data); perr == nil && len(pngData) > 0 {
			return pngData, nil
		}
		if runtime.GOOS == "darwin" {
			return convertIconViaSips(iconPath)
		}
	}
	return nil, fmt.Errorf("unsupported icon format %q", ext)
}

// ExtractICNSPNG parses an Apple ICNS container in pure Go and returns the
// cleanest embedded PNG chunk for UI icon rendering (preferring 64px-256px).
func ExtractICNSPNG(data []byte) ([]byte, error) {
	if len(data) < 16 || string(data[:4]) != "icns" {
		return nil, errors.New("not a valid icns file")
	}
	type pngCandidate struct {
		width int
		bytes []byte
	}
	var cands []pngCandidate
	pos := 8
	for pos+8 <= len(data) {
		sz := int(binary.BigEndian.Uint32(data[pos+4 : pos+8]))
		if sz < 8 || pos+sz > len(data) {
			break
		}
		payload := data[pos+8 : pos+sz]
		if len(payload) >= 24 && bytes.HasPrefix(payload, pngMagic) {
			w := int(binary.BigEndian.Uint32(payload[16:20]))
			if w > 0 {
				cp := make([]byte, len(payload))
				copy(cp, payload)
				cands = append(cands, pngCandidate{width: w, bytes: cp})
			}
		}
		pos += sz
	}
	if len(cands) == 0 {
		return nil, errors.New("no embedded PNG chunks in icns")
	}
	// Prefer the smallest PNG with width >= 64 (ideal crisp 2x/3x Retina source
	// for 16-20pt UI icons without decoding huge 1024px bitmaps).
	bestIdx := -1
	for i, c := range cands {
		if c.width >= 64 {
			if bestIdx == -1 || c.width < cands[bestIdx].width {
				bestIdx = i
			}
		}
	}
	if bestIdx >= 0 {
		return cands[bestIdx].bytes, nil
	}
	// Otherwise pick the largest available PNG chunk (e.g. 32x32).
	bestIdx = 0
	for i := 1; i < len(cands); i++ {
		if cands[i].width > cands[bestIdx].width {
			bestIdx = i
		}
	}
	return cands[bestIdx].bytes, nil
}

func convertIconViaSips(iconPath string) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "mycode-edicon-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	outPath := filepath.Join(tmpDir, "icon.png")
	if err := exec.Command("sips", "-s", "format", "png", "-z", "64", "64", iconPath, "--out", outPath).Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(outPath)
}

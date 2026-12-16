package sdui

import (
	"strings"
	"sync"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type sduiIconSpec struct {
	svg *ui.SVG
	col func(pal components.Palette) s.Color
}

var (
	sduiIconsOnce sync.Once
	sduiIconsMap  map[string]sduiIconSpec
)

func mustSDUISVG(src string) *ui.SVG {
	svg, err := ui.ParseSVG([]byte(src))
	if err != nil {
		panic("sdui: invalid inline svg: " + err.Error())
	}
	return svg
}

func sduiSVG16(shapes string) *ui.SVG {
	return mustSDUISVG(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
			shapes + `</svg>`,
	)
}

func sduiSVG24(shapes string) *ui.SVG {
	return mustSDUISVG(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` +
			shapes + `</svg>`,
	)
}

func initSDUIIcons() map[string]sduiIconSpec {
	sduiIconsOnce.Do(func() {
		folderBlue := s.LightDark(s.Hex("#4B8AE8"), s.Hex("#6BA6FF"))
		goCyan := s.LightDark(s.Hex("#0097B2"), s.Hex("#38BDF8"))
		tsBlue := s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))
		jsAmber := s.LightDark(s.Hex("#CA8A04"), s.Hex("#FACC15"))
		pyBlue := s.LightDark(s.Hex("#3B6FD8"), s.Hex("#60A5FA"))
		rustCoral := s.LightDark(s.Hex("#C2542D"), s.Hex("#FB923C"))
		webRose := s.LightDark(s.Hex("#E11D48"), s.Hex("#FB7185"))
		jsonViolet := s.LightDark(s.Hex("#7C3AED"), s.Hex("#A78BFA"))
		mdSky := s.LightDark(s.Hex("#0284C7"), s.Hex("#38BDF8"))
		shellGreen := s.LightDark(s.Hex("#059669"), s.Hex("#34D399"))
		gitOrange := s.LightDark(s.Hex("#DC4C2E"), s.Hex("#F87171"))
		imagePink := s.LightDark(s.Hex("#C026D3"), s.Hex("#E879F9"))
		dbTeal := s.LightDark(s.Hex("#0D9488"), s.Hex("#2DD4BF"))
		cfgIndigo := s.LightDark(s.Hex("#6366F1"), s.Hex("#818CF8"))

		// Base reusable file-shape SVGs.
		filePlainSVG := sduiSVG24(`<path d="M6.4 3.2h7.4l4.8 4.8v10.8a2.0 2.0 0 0 1-2.0 2.0H6.4a2.0 2.0 0 0 1-2.0-2.0V5.2a2.0 2.0 0 0 1 2.0-2.0z"/><path d="M13.6 3.2v4.8h5.0"/>`)
		fileTextSVG := sduiSVG24(`<path d="M6.4 3.2h7.4l4.8 4.8v10.8a2.0 2.0 0 0 1-2.0 2.0H6.4a2.0 2.0 0 0 1-2.0-2.0V5.2a2.0 2.0 0 0 1 2.0-2.0z"/><path d="M13.6 3.2v4.8h5.0M8.2 12.2h7.6M8.2 15.8h5.4"/>`)
		fileCodeSVG := sduiSVG24(`<path d="M6.4 3.2h7.4l4.8 4.8v10.8a2.0 2.0 0 0 1-2.0 2.0H6.4a2.0 2.0 0 0 1-2.0-2.0V5.2a2.0 2.0 0 0 1 2.0-2.0z"/><path d="M13.6 3.2v4.8h5.0M10.2 12.6L8.2 14.6l2.0 2.0M13.8 12.6l2.0 2.0-2.0 2.0"/>`)
		fileJsonSVG := sduiSVG24(`<path d="M8.6 5.2c-1.4 0-2.2.8-2.2 2.2v2.4c0 1.2-.8 2.2-2.0 2.2 1.2 0 2.0 1.0 2.0 2.2v2.4c0 1.4.8 2.2 2.2 2.2"/><path d="M15.4 5.2c1.4 0 2.2.8 2.2 2.2v2.4c0 1.2.8 2.2 2.0 2.2-1.2 0-2.0 1.0-2.0 2.2v2.4c0 1.4-.8 2.2-2.2 2.2"/>`)
		fileTermSVG := sduiSVG24(`<rect x="3.2" y="4.4" width="17.6" height="15.2" rx="2.6"/><path d="M7.2 9.6L10.4 12.2l-3.2 2.6M12.4 14.8h4.4"/>`)
		fileImageSVG := sduiSVG24(`<rect x="3.4" y="4.2" width="17.2" height="15.6" rx="2.6"/><circle cx="8.8" cy="9.4" r="1.5"/><path d="M20.4 15.4l-4.4-4.4-6.8 6.8"/>`)
		fileLockSVG := sduiSVG24(`<rect x="5.0" y="10.8" width="14.0" height="9.4" rx="2.2"/><path d="M8.2 10.8V7.8a3.8 3.8 0 0 1 7.6 0v3.0"/>`)
		fileDbSVG := sduiSVG24(`<ellipse cx="12" cy="6.2" rx="7.6" ry="2.8"/><path d="M4.4 6.2v11.6c0 1.5 3.4 2.8 7.6 2.8s7.6-1.3 7.6-2.8V6.2"/><path d="M4.4 12c0 1.5 3.4 2.8 7.6 2.8s7.6-1.3 7.6-2.8"/>`)
		fileConfigSVG := sduiSVG24(`<path d="M4.2 7.0h4.2M12.6 7.0h7.2M4.2 12.0h9.4M17.8 12.0h2.0M4.2 17.0h5.2M13.6 17.0h6.2"/><circle cx="10.4" cy="7.0" r="2.0"/><circle cx="15.6" cy="12.0" r="2.0"/><circle cx="11.4" cy="17.0" r="2.0"/>`)

		folderClosedSVG := sduiSVG24(`<path d="M3.2 6.8a2.2 2.2 0 0 1 2.2-2.2h4.0l2.0 2.2h7.2a2.2 2.2 0 0 1 2.2 2.2v8.2a2.2 2.2 0 0 1-2.2 2.2H5.4a2.2 2.2 0 0 1-2.2-2.2V6.8z"/>`)
		folderOpenSVG := sduiSVG24(`<path d="M3.2 7.0a2.2 2.2 0 0 1 2.2-2.2h3.8l1.9 2.1h6.8a2.0 2.0 0 0 1 2.0 2.0v1.4H5.4l-2.2 8.2V7.0z"/><path d="M3.2 18.6l2.1-8.2h15.5l-1.9 7.2a2.0 2.0 0 0 1-1.9 1.5H5.0a1.8 1.8 0 0 1-1.8-.5z"/>`)

		sduiIconsMap = map[string]sduiIconSpec{
			// UI & Toolbar icons
			"search":        {svg: sduiSVG24(`<circle cx="10.8" cy="10.8" r="6.8"/><path d="M15.8 15.8l4.8 4.8"/>`)},
			"refresh":       {svg: sduiSVG16(`<path d="M13 8a5 5 0 1 1-1.4-3.5M13 2.8v2.8h-2.8"/>`)},
			"collapse_all":  {svg: sduiSVG16(`<path d="M5.2 3.8L8 6.4l2.8-2.6M5.2 12.2L8 9.6l2.8 2.6"/>`)},
			"expand_all":    {svg: sduiSVG16(`<path d="M5.2 6.2L8 3.6l2.8 2.6M5.2 9.8L8 12.4l2.8-2.6"/>`)},
			"eye":           {svg: sduiSVG24(`<path d="M2.6 12c1.6-3.6 5.2-6.2 9.4-6.2s7.8 2.6 9.4 6.2c-1.6 3.6-5.2 6.2-9.4 6.2s-7.8-2.6-9.4-6.2z"/><circle cx="12" cy="12" r="2.8"/>`)},
			"eye_off":       {svg: sduiSVG24(`<path d="M3.6 3.6l16.8 16.8"/><path d="M10.4 6.2A9.2 9.2 0 0 1 12 6.0c5.0 0 8.6 4.4 9.2 6.0a11.4 11.4 0 0 1-2.5 3.4"/><path d="M6.4 8.2A11.8 11.8 0 0 0 2.8 12c.7 1.6 4.2 6.0 9.2 6.0 1.4 0 2.7-.3 3.9-.9"/><path d="M9.8 9.8a3.1 3.1 0 0 0 4.4 4.4"/>`)},
			"sort":          {svg: sduiSVG24(`<path d="M4.2 6.8h15.6M6.8 12.0h10.4M9.6 17.2h4.8"/>`)},
			"git_branch":    {svg: sduiSVG24(`<path d="M6.8 3.8v11.6"/><circle cx="17.2" cy="6.6" r="2.6"/><circle cx="6.8" cy="18.0" r="2.6"/><path d="M17.2 9.2a8.8 8.8 0 0 1-7.8 8.7"/>`)},
			"workflow":      {svg: sduiSVG24(`<rect x="3.2" y="3.2" width="7.2" height="7.2" rx="1.8"/><path d="M6.8 10.4v4.6a2.2 2.2 0 0 0 2.2 2.2h4.6"/><rect x="13.6" y="13.6" width="7.2" height="7.2" rx="1.8"/>`)},
			"copy":          {svg: sduiSVG16(`<rect x="5.5" y="5.5" width="7.5" height="7.5" rx="1.6"/><path d="M10.5 5.5V4.2A1.2 1.2 0 0 0 9.3 3H4.2A1.2 1.2 0 0 0 3 4.2v5.1a1.2 1.2 0 0 0 1.2 1.2h1.3"/>`)},
			"at":            {svg: sduiSVG24(`<circle cx="12" cy="12" r="3.6"/><path d="M15.6 8.4v4.4a2.4 2.4 0 0 0 4.8 0V12a8.4 8.4 0 1 0-3.4 6.7"/>`)},
			"folder_tree":   {svg: sduiSVG24(`<path d="M19.6 10.0a1.2 1.2 0 0 0 1.2-1.2V6.2a1.2 1.2 0 0 0-1.2-1.2h-2.4a1.0 1.0 0 0 1-.8-.4l-.8-1.0a1.0 1.0 0 0 0-.8-.4h-1.8a1.2 1.2 0 0 0-1.2 1.2v4.4a1.2 1.2 0 0 0 1.2 1.2h6.6z"/><path d="M19.6 20.6a1.2 1.2 0 0 0 1.2-1.2v-2.6a1.2 1.2 0 0 0-1.2-1.2h-2.6a1.0 1.0 0 0 1-.8-.5l-.5-.9a1.0 1.0 0 0 0-.9-.5h-1.8a1.2 1.2 0 0 0-1.2 1.2v4.5a1.2 1.2 0 0 0 1.2 1.2h6.6z"/><path d="M3.6 5.2a2.0 2.0 0 0 0 2.0 2.0h2.8M3.6 3.4v12.4a2.0 2.0 0 0 0 2.0 2.0h2.8"/>`)},
			"chevron_right": {svg: sduiSVG16(`<path d="M6 3.5L10.5 8 6 12.5"/>`)},
			"chevron_down":  {svg: sduiSVG16(`<path d="M4.2 6.2L8 10l3.8-3.8"/>`)},
			"x":             {svg: sduiSVG16(`<path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/>`)},
			"corner_enter":  {svg: sduiSVG16(`<path d="M12.5 4.5v3.2a2.2 2.2 0 0 1-2.2 2.2H4.2M6.8 7.4L4.2 9.9l2.6 2.5"/>`)},
			"qr_code":       {svg: sduiSVG24(`<rect x="3.4" y="3.4" width="6.6" height="6.6" rx="1.2"/><rect x="14.0" y="3.4" width="6.6" height="6.6" rx="1.2"/><rect x="3.4" y="14.0" width="6.6" height="6.6" rx="1.2"/><path d="M14.0 14.0h2.8v2.8h-2.8zM20.6 14.0h-1.0M20.6 20.6h-3.8v-1.0M14.0 20.6v-1.0"/>`)},
			"key":           {svg: sduiSVG24(`<circle cx="8.2" cy="14.6" r="4.0"/><path d="M11.2 11.8l8.6-8.6M16.4 6.6l2.6 2.6M13.8 9.2l2.0 2.0"/>`)},
			"settings":      {svg: sduiSVG24(`<path d="M4.0 6.8h4.2M12.6 6.8h7.4M4.0 12.0h9.4M17.8 12.0h2.2M4.0 17.2h5.2M13.6 17.2h6.4"/><circle cx="10.4" cy="6.8" r="2.1"/><circle cx="15.6" cy="12.0" r="2.1"/><circle cx="11.4" cy="17.2" r="2.1"/>`)},
			"shield":        {svg: sduiSVG24(`<path d="M12 3.0L4.4 6.2v5.6c0 4.6 3.2 7.8 7.6 9.2 4.4-1.4 7.6-4.6 7.6-9.2V6.2L12 3.0z"/><path d="M8.8 12.2l2.2 2.2 4.4-4.6"/>`)},
			"send":          {svg: sduiSVG24(`<path d="M20.4 3.6L10.4 13.6"/><path d="M20.4 3.6l-6.2 16.8-3.8-6.8-6.8-3.8L20.4 3.6z"/>`)},
			"plug":          {svg: sduiSVG24(`<path d="M12 22v-5"/><path d="M9 8V2"/><path d="M15 8V2"/><path d="M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8Z"/>`)},
			"trash":         {svg: sduiSVG24(`<path d="M4.0 6.4h16.0M18.2 6.4l-.9 12.6a2.0 2.0 0 0 1-2.0 1.8H8.7a2.0 2.0 0 0 1-2.0-1.8L5.8 6.4"/><path d="M10.0 10.8v5.8M14.0 10.8v5.8M9.2 6.4V4.4a1.2 1.2 0 0 1 1.2-1.2h3.2a1.2 1.2 0 0 1 1.2 1.2v2.0"/>`)},
			"power":         {svg: sduiSVG24(`<path d="M12 3.4v8.2"/><path d="M16.9 6.6a7.8 7.8 0 1 1-9.8 0"/>`)},
			"check":         {svg: sduiSVG16(`<path d="M3.6 8.4L6.6 11.4L12.6 4.8"/>`)},
			"check_circle":  {svg: sduiSVG24(`<circle cx="12" cy="12" r="8.6"/><path d="M8.5 12.2l2.4 2.4 4.8-5.0"/>`)},
			"plus":          {svg: sduiSVG24(`<path d="M12 5.0v14.0M5.0 12h14.0"/>`)},
			"edit":          {svg: sduiSVG24(`<path d="M12.4 19.6h7.6"/><path d="M16.2 4.4a2.1 2.1 0 1 1 3.0 3.0L8.0 18.6l-4.0 1.0 1.0-4.0L16.2 4.4z"/>`)},
			"star":          {svg: sduiSVG24(`<path d="M12 3.4l2.5 5.1 5.6.8-4.0 3.9.9 5.6L12 16.2 7.0 18.8l.9-5.6-4.0-3.9 5.6-.8L12 3.4z"/>`)},
			"star_filled":   {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="#F59E0B" stroke="#F59E0B" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3.4l2.5 5.1 5.6.8-4.0 3.9.9 5.6L12 16.2 7.0 18.8l.9-5.6-4.0-3.9 5.6-.8L12 3.4z"/></svg>`)},
			"grid":          {svg: sduiSVG24(`<rect x="3.6" y="3.6" width="7.0" height="7.0" rx="1.6"/><rect x="13.4" y="3.6" width="7.0" height="7.0" rx="1.6"/><rect x="3.6" y="13.4" width="7.0" height="7.0" rx="1.6"/><rect x="13.4" y="13.4" width="7.0" height="7.0" rx="1.6"/>`)},
			"list":          {svg: sduiSVG24(`<path d="M8.4 6.4h11.6M8.4 12.0h11.6M8.4 17.6h11.6"/><circle cx="4.6" cy="6.4" r="1.1" fill="currentColor" stroke="none"/><circle cx="4.6" cy="12.0" r="1.1" fill="currentColor" stroke="none"/><circle cx="4.6" cy="17.6" r="1.1" fill="currentColor" stroke="none"/>`)},
			"users":         {svg: sduiSVG24(`<circle cx="9.2" cy="8.2" r="3.4"/><path d="M3.2 19.6v-1.2a4.6 4.6 0 0 1 4.6-4.6h2.8a4.6 4.6 0 0 1 4.6 4.6v1.2"/><path d="M15.4 5.2a3.2 3.2 0 0 1 0 6.0"/><path d="M17.2 14.0a4.4 4.4 0 0 1 3.6 4.3v1.3"/>`)},
			"bot":           {svg: sduiSVG24(`<path d="M12 3.6v3.0M9.6 3.6h4.8"/><rect x="4.0" y="6.6" width="16.0" height="12.6" rx="3.4"/><path d="M2.2 11.4v3.2M21.8 11.4v3.2"/><circle cx="9.2" cy="12.9" r="1.2" fill="currentColor" stroke="none"/><circle cx="14.8" cy="12.9" r="1.2" fill="currentColor" stroke="none"/>`)},
			"archive":       {svg: sduiSVG24(`<rect x="3.2" y="4.2" width="17.6" height="4.4" rx="1.2"/><path d="M4.8 8.6v9.2a2.0 2.0 0 0 0 2.0 2.0h10.4a2.0 2.0 0 0 0 2.0-2.0V8.6"/><path d="M9.6 12.8h4.8"/>`)},
			"stop":          {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="6" width="12" height="12" rx="2.5"/></svg>`)},
			"chat":          {svg: sduiSVG24(`<path d="M4.2 6.8a2.6 2.6 0 0 1 2.6-2.6h10.4a2.6 2.6 0 0 1 2.6 2.6v6.8a2.6 2.6 0 0 1-2.6 2.6H8.8L4.2 19.6V6.8z"/><path d="M8.6 9.0h6.8M8.6 12.2h4.4"/>`)},
			"sparkles":      {svg: sduiSVG24(`<path d="M12 3.4l1.9 5.3 5.3 1.9-5.3 1.9L12 17.8l-1.9-5.3-5.3-1.9 5.3-1.9L12 3.4z"/><path d="M18.6 15.2l.7 1.9 1.9.7-1.9.7-.7 1.9-.7-1.9-1.9-.7 1.9-.7.7-1.9z" fill="currentColor" stroke="none"/>`)},
			"arrow_up":      {svg: sduiSVG24(`<path d="M12 18.8V5.2M6.4 10.8L12 5.2l5.6 5.6"/>`)},
			"arrow_down":    {svg: sduiSVG24(`<path d="M12 5.2v13.6M6.4 13.2L12 18.8l5.6-5.6"/>`)},
			"arrow_left":    {svg: sduiSVG24(`<path d="M18.8 12H5.2M10.8 6.4L5.2 12l5.6 5.6"/>`)},
			"arrow_right":   {svg: sduiSVG24(`<path d="M5.2 12h13.6M13.2 6.4L18.8 12l-5.6 5.6"/>`)},
			"clock":         {svg: sduiSVG24(`<circle cx="12" cy="12" r="8.6"/><path d="M12 7.6v4.6l3.2 1.8"/>`)},
			"layers":        {svg: sduiSVG24(`<path d="M12 3.8L3.6 8.2 12 12.6l8.4-4.4L12 3.8z"/><path d="M3.6 12.2L12 16.6l8.4-4.4"/><path d="M3.6 16.2L12 20.6l8.4-4.4"/>`)},
			"code":          {svg: sduiSVG24(`<path d="M8.4 7.6L3.8 12l4.6 4.4M15.6 7.6L20.2 12l-4.6 4.4M13.4 5.4l-2.8 13.2"/>`)},
			"wrench":        {svg: sduiSVG24(`<path d="M14.6 6.4a1.0 1.0 0 0 0 0 1.4l1.6 1.6a1.0 1.0 0 0 0 1.4 0l3.4-3.4a5.6 5.6 0 0 1-7.4 7.4l-6.6 6.6a2.0 2.0 0 1 1-2.8-2.8l6.6-6.6a5.6 5.6 0 0 1 7.4-7.4l-3.6 3.2z"/>`)},

			// Official 9 IM platform brand badges (full-color rounded icon tiles)
			"im_wechat":   {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#07C160"/><path fill="#FFFFFF" d="M9.6 6.2C6.4 6.2 3.8 8.3 3.8 11c0 1.5.8 2.8 2.1 3.7l-.5 1.7 1.9-.9c.7.2 1.5.3 2.3.3.3 0 .6 0 .9-.1-.2-.5-.3-1.1-.3-1.7 0-2.7 2.4-4.8 5.5-4.8h.5C15.5 7.4 12.8 6.2 9.6 6.2zM7.8 9.8a.9.9 0 1 1 0-1.8.9.9 0 0 1 0 1.8zm3.7 0a.9.9 0 1 1 0-1.8.9.9 0 0 1 0 1.8z"/><path fill="#FFFFFF" opacity="0.96" d="M15.7 10.4c-2.6 0-4.7 1.8-4.7 4 0 2.2 2.1 4 4.7 4 .6 0 1.2-.1 1.8-.3l1.5.8-.4-1.4c1.1-.8 1.8-1.9 1.8-3.1 0-2.2-2.1-4-4.7-4zm-1.6 3.2a.75.75 0 1 1 0-1.5.75.75 0 0 1 0 1.5zm3.2 0a.75.75 0 1 1 0-1.5.75.75 0 0 1 0 1.5z"/></svg>`)},
			"im_feishu":   {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#EBF3FF"/><path fill="#00D6B9" d="M7.6 5.0h6.4c1.0 0 1.8.5 2.3 1.4.9 1.5 1.3 2.9 1.3 4.2-1.7-.5-3.6-.1-5.3 1.2-1.2-2.2-2.8-4.5-4.7-6.8z"/><path fill="#1456F0" d="M10.7 12.8c2.8-2.5 4.9-3.6 8.1-2.1-1.0 1.2-1.9 3.6-3.3 4.6-1.4 1.1-3.3.4-4.8-.5v-2.0z"/><path fill="#3370FF" d="M5.2 8.3c3.0 3.1 6.2 5.2 8.8 4.9.9-.1 1.9-.6 2.9-1.5-.9 2.3-2.2 4.1-4.3 5.1-2.1 1.0-4.7.4-6.3-.6a2.4 2.4 0 0 1-1.1-2.0V8.3z"/></svg>`)},
			"im_dingtalk": {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#1677FF"/><path fill="#FFFFFF" d="M17.8 11.4c-2.9-2.2-6.1-5.1-9.7-8.2-.3-.2-.5-.1-.6.2-.8 2.1 0 4.0 1.2 5.1 1.2 1.1 3.1 2.1 4.3 2.6-2.1-.9-3.6-1.6-5.6-3.1-.2-.2-.4-.1-.5.2-.1 2.0 1.1 3.6 2.6 4.1.9.3 1.9.5 2.8.6-1.2 0-2.6-.3-3.8-.7-.3-.1-.3.1-.3.3.2.8 1.3 2.1 3.0 2.4h.9l-1.2 2.0c-.1.1 0 .2.1.2h1.5l-2.1 3.5c-.1.1.1.2.2.1l6.6-4.8c.1-.1.1-.2-.1-.2h-1.4l2.1-2.1c.5-.6.8-1.6-.1-2.2z"/></svg>`)},
			"im_wecom":    {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#EEF4FF"/><path fill="none" stroke="#2684FF" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" d="M16.9 14.2c.9-1.0 1.4-2.2 1.4-3.5 0-3.3-3.1-5.9-6.9-5.9S4.5 7.4 4.5 10.7s3.1 5.9 6.9 5.9c1.0 0 2.0-.2 2.8-.5"/><circle cx="15.8" cy="15.4" r="1.5" fill="#2684FF"/><circle cx="18.8" cy="13.8" r="1.15" fill="#F59E0B"/><circle cx="18.9" cy="17.5" r="1.05" fill="#10B981"/><circle cx="15.3" cy="18.3" r="0.9" fill="#EF4444"/></svg>`)},
			"im_qq":       {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#12B7F5"/><path fill="#FFFFFF" d="M12 4.4c-2.9 0-4.8 2.1-4.8 5.2v.6c-1.1 1.2-1.7 2.8-1.5 4.0.1.7.6.9 1.1.5.3-.3.6-.7.8-1.1.2 1.2.8 2.3 1.7 3.0-.8.3-1.4.8-1.4 1.4 0 .7 1.1 1.2 2.5 1.2.9 0 1.4-.2 1.6-.5.2.3.7.5 1.6.5 1.4 0 2.5-.5 2.5-1.2 0-.6-.6-1.1-1.4-1.4.9-.7 1.5-1.8 1.7-3.0.2.4.5.8.8 1.1.5.4 1.0.2 1.1-.5.2-1.2-.4-2.8-1.5-4.0v-.6c0-3.1-1.9-5.2-4.8-5.2z"/></svg>`)},
			"im_slack":    {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#4A154B"/><path fill="#36C5F0" d="M8.5 10.6a1.4 1.4 0 1 1 0-2.8h1.4v1.4a1.4 1.4 0 0 1-1.4 1.4zm0-3.6H5.7a1.4 1.4 0 0 1 0-2.8h2.8a1.4 1.4 0 0 1 0 2.8z" transform="translate(0,3.2)"/><path fill="#2EB67D" d="M13.4 8.5a1.4 1.4 0 1 1 2.8 0v1.4h-1.4a1.4 1.4 0 0 1-1.4-1.4zm-1.4 0V5.7a1.4 1.4 0 1 1 2.8 0v2.8a1.4 1.4 0 1 1-2.8 0z" transform="translate(-0.6,0.2)"/><path fill="#ECB22E" d="M15.5 13.4a1.4 1.4 0 1 1 0 2.8h-1.4v-1.4a1.4 1.4 0 0 1 1.4-1.4zm0-1.4h2.8a1.4 1.4 0 1 1 0 2.8h-2.8a1.4 1.4 0 1 1 0-2.8z" transform="translate(-0.2,0.4)"/><path fill="#E01E5A" d="M10.6 15.5a1.4 1.4 0 1 1-2.8 0v-1.4h1.4a1.4 1.4 0 0 1 1.4 1.4zm1.4 0v2.8a1.4 1.4 0 1 1-2.8 0v-2.8a1.4 1.4 0 1 1 2.8 0z" transform="translate(0.6,-0.2)"/></svg>`)},
			"im_telegram": {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#26A5E4"/><path fill="#FFFFFF" d="M18.6 6.4L5.2 11.6c-.9.4-.9.9-.2 1.1l3.4 1.1 7.9-5.0c.4-.2.7-.1.4.1l-6.4 5.8-.2 3.5c.4 0 .5-.2.7-.4l1.8-1.7 3.7 2.7c.7.4 1.2.2 1.3-.6l2.4-11.2c.2-1.0-.4-1.4-1.4-1.0z"/></svg>`)},
			"im_discord":  {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#5865F2"/><path fill="#FFFFFF" d="M17.5 7.5a12.5 12.5 0 0 0-3.1-1.0l-.3.7a11.4 11.4 0 0 0-4.2 0l-.3-.7a12.5 12.5 0 0 0-3.1 1.0C4.5 10.5 4.0 13.4 4.3 16.3a12.7 12.7 0 0 0 3.8 1.9l.8-1.3c-.6-.2-1.1-.5-1.6-.8l.4-.3c2.8 1.3 5.9 1.3 8.6 0l.4.3c-.5.3-1.0.6-1.6.8l.8 1.3a12.7 12.7 0 0 0 3.8-1.9c.3-3.4-.5-6.3-2.2-8.8zM9.6 14.5c-.8 0-1.4-.7-1.4-1.6s.6-1.6 1.4-1.6 1.4.7 1.4 1.6-.6 1.6-1.4 1.6zm4.8 0c-.8 0-1.4-.7-1.4-1.6s.6-1.6 1.4-1.6 1.4.7 1.4 1.6-.6 1.6-1.4 1.6z"/></svg>`)},
			"im_whatsapp": {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#25D366"/><path fill="#FFFFFF" d="M12.0 4.6a7.3 7.3 0 0 0-6.3 11.0L4.8 19.2l3.7-.9a7.3 7.3 0 1 0 3.5-13.7zm0 13.3a6.0 6.0 0 0 1-3.1-.8l-.2-.1-2.2.6.6-2.1-.1-.2a6.0 6.0 0 1 1 5.0 2.6zm3.3-4.5c-.2-.1-1.1-.5-1.2-.6-.2-.1-.3-.1-.4.1-.1.2-.5.6-.6.7-.1.1-.2.1-.4 0-.9-.4-1.6-1.1-2.1-2.0-.1-.2 0-.3.1-.4l.4-.4c.1-.1.1-.2.1-.4 0-.1-.4-1.0-.6-1.4-.1-.3-.3-.3-.4-.3h-.4c-.1 0-.4.1-.6.3-.2.2-.8.8-.8 1.9s.8 2.2.9 2.4c.1.1 1.6 2.5 3.9 3.4.5.2 1.0.4 1.3.5.5.2 1.0.1 1.4.1.4-.1 1.3-.5 1.5-1.0.2-.5.2-.9.1-1.0-.1-.1-.2-.1-.4-.2z"/></svg>`)},

			// Issue Tracker platform brand badges (full-color rounded icon tiles)
			"tracker_linear": {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#5E6AD2"/><path fill="#FFFFFF" d="M5.4 13.7a6.9 6.9 0 0 0 4.9 4.9l-4.9-4.9zm-.3-2.2l7.4 7.4c.5-.1 1.0-.2 1.4-.4L5.5 10.1c-.2.4-.3.9-.4 1.4zm1.1-2.5l8.8 8.8c.4-.2.7-.5 1.0-.8L7.0 8.0c-.3.3-.6.6-.8 1.0zm2.0-1.9l8.7 8.7A6.9 6.9 0 0 0 8.2 7.1z"/></svg>`)},
			"tracker_github": {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#1F2328"/><path fill="#FFFFFF" d="M12 5.0a7.0 7.0 0 0 0-2.21 13.64c.35.06.48-.15.48-.34v-1.22c-1.95.42-2.36-.94-2.36-.94-.32-.81-.78-1.02-.78-1.02-.64-.44.05-.43.05-.43.7.05 1.08.73 1.08.73.63 1.08 1.65.77 2.05.59.06-.46.25-.77.45-.95-1.56-.18-3.2-.78-3.2-3.48 0-.77.27-1.4.72-1.89-.07-.18-.31-.89.07-1.86 0 0 .59-.19 1.93.72a6.7 6.7 0 0 1 3.52 0c1.34-.91 1.93-.72 1.93-.72.38.97.14 1.68.07 1.86.45.49.72 1.12.72 1.89 0 2.71-1.64 3.3-3.21 3.47.25.22.48.65.48 1.32v1.95c0 .19.13.41.48.34A7.0 7.0 0 0 1 12 5.0z"/></svg>`)},
			"tracker_gitlab": {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#FFF1EA"/><path fill="#E24329" d="M12 18.9l2.6-8.0H9.4L12 18.9z"/><path fill="#FC6D26" d="M12 18.9l-2.6-8.0H5.5L12 18.9z"/><path fill="#FCA326" d="M5.5 10.9l-.8 2.4a.6.6 0 0 0 .2.6L12 18.9 5.5 10.9z"/><path fill="#E24329" d="M5.5 10.9h3.9L7.7 5.7a.3.3 0 0 0-.6 0l-1.6 5.2z"/><path fill="#FC6D26" d="M12 18.9l2.6-8.0h3.9L12 18.9z"/><path fill="#FCA326" d="M18.5 10.9l.8 2.4a.6.6 0 0 1-.2.6L12 18.9l6.5-8.0z"/><path fill="#E24329" d="M18.5 10.9h-3.9l1.7-5.2a.3.3 0 0 1 .6 0l1.6 5.2z"/></svg>`)},
			"tracker_local":  {svg: mustSDUISVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#0D9488"/><rect x="5.4" y="6.0" width="3.6" height="12.0" rx="1.2" fill="#FFFFFF"/><rect x="10.2" y="6.0" width="3.6" height="8.4" rx="1.2" fill="#FFFFFF" opacity="0.9"/><rect x="15.0" y="6.0" width="3.6" height="5.8" rx="1.2" fill="#FFFFFF" opacity="0.72"/></svg>`)},

			// Folders
			"folder":            {svg: folderClosedSVG, col: func(components.Palette) s.Color { return folderBlue }},
			"folder_open":       {svg: folderOpenSVG, col: func(components.Palette) s.Color { return folderBlue }},
			"folder_muted":      {svg: folderClosedSVG, col: func(pal components.Palette) s.Color { return pal.TextMuted }},
			"folder_open_muted": {svg: folderOpenSVG, col: func(pal components.Palette) s.Color { return pal.TextMuted }},

			// Semantic file types
			"file":        {svg: filePlainSVG, col: func(pal components.Palette) s.Color { return pal.TextMuted }},
			"file_code":   {svg: fileCodeSVG, col: func(pal components.Palette) s.Color { return pal.TextSecondary }},
			"file_go":     {svg: fileCodeSVG, col: func(components.Palette) s.Color { return goCyan }},
			"file_ts":     {svg: fileCodeSVG, col: func(components.Palette) s.Color { return tsBlue }},
			"file_js":     {svg: fileCodeSVG, col: func(components.Palette) s.Color { return jsAmber }},
			"file_py":     {svg: fileCodeSVG, col: func(components.Palette) s.Color { return pyBlue }},
			"file_rust":   {svg: fileCodeSVG, col: func(components.Palette) s.Color { return rustCoral }},
			"file_web":    {svg: fileCodeSVG, col: func(components.Palette) s.Color { return webRose }},
			"file_json":   {svg: fileJsonSVG, col: func(components.Palette) s.Color { return jsonViolet }},
			"file_md":     {svg: fileTextSVG, col: func(components.Palette) s.Color { return mdSky }},
			"file_shell":  {svg: fileTermSVG, col: func(components.Palette) s.Color { return shellGreen }},
			"file_git":    {svg: sduiSVG24(`<path d="M6.8 3.8v11.6"/><circle cx="17.2" cy="6.6" r="2.6"/><circle cx="6.8" cy="18.0" r="2.6"/><path d="M17.2 9.2a8.8 8.8 0 0 1-7.8 8.7"/>`), col: func(components.Palette) s.Color { return gitOrange }},
			"file_image":  {svg: fileImageSVG, col: func(components.Palette) s.Color { return imagePink }},
			"file_db":     {svg: fileDbSVG, col: func(components.Palette) s.Color { return dbTeal }},
			"file_config": {svg: fileConfigSVG, col: func(components.Palette) s.Color { return cfgIndigo }},
			"file_lock":   {svg: fileLockSVG, col: func(pal components.Palette) s.Color { return pal.TextMuted }},
		}
	})
	return sduiIconsMap
}

func isFullColorBrandIcon(name string) bool {
	k := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(k, "im_") || strings.HasPrefix(k, "tracker_")
}

func resolveSDUIIcon(name string, pal components.Palette) (*ui.SVG, s.Color, bool) {
	k := strings.ToLower(strings.TrimSpace(name))
	if k == "" {
		return nil, s.Color{}, false
	}
	spec, ok := initSDUIIcons()[k]
	if !ok || spec.svg == nil {
		return nil, s.Color{}, false
	}
	col := pal.TextSecondary
	if spec.col != nil {
		col = spec.col(pal)
	}
	return spec.svg, col, true
}

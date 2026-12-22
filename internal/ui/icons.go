package mycodeui

import (
	"embed"
	"strings"
	"sync"

	"mycode/internal/agent"
	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// icons holds parsed SVG vector assets once at package initialization so every
// frame reuses the parsed geometry without allocations.
type iconSet struct {
	logo          *ui.SVG
	logoMono      *ui.SVG
	plus          *ui.SVG
	minus         *ui.SVG
	search        *ui.SVG
	folder        *ui.SVG
	folderPlus    *ui.SVG
	branch        *ui.SVG
	terminal      *ui.SVG
	check         *ui.SVG
	unreadDot     *ui.SVG
	hand          *ui.SVG
	chevronD      *ui.SVG
	chevronL      *ui.SVG
	chevronR      *ui.SVG
	chevronsOut   *ui.SVG
	chevronsIn    *ui.SVG
	file          *ui.SVG
	fileCode      *ui.SVG
	gitDiff       *ui.SVG
	goal          *ui.SVG
	pause         *ui.SVG
	resume        *ui.SVG
	paperclip     *ui.SVG
	edit          *ui.SVG
	squarePen     *ui.SVG
	send          *ui.SVG
	closeX        *ui.SVG
	sun           *ui.SVG
	moon          *ui.SVG
	claude        *ui.SVG
	gemini        *ui.SVG
	antigravity   *ui.SVG
	external      *ui.SVG
	split         *ui.SVG
	chatIcon      *ui.SVG
	pin           *ui.SVG
	copyIcon      *ui.SVG
	closeOthers   *ui.SVG
	arrowRight    *ui.SVG
	arrowLeft     *ui.SVG
	arrowDown     *ui.SVG
	arrowUp       *ui.SVG
	noColor       *ui.SVG
	settings      *ui.SVG
	sliders       *ui.SVG
	paletteIcon   *ui.SVG
	bell          *ui.SVG
	refresh       *ui.SVG
	gauge         *ui.SVG
	shield        *ui.SVG
	info          *ui.SVG
	stopSquare    *ui.SVG
	trash         *ui.SVG
	panelLeft     *ui.SVG
	panelRight    *ui.SVG
	panelBottom   *ui.SVG
	maximize      *ui.SVG
	minimize      *ui.SVG
	folderTree    *ui.SVG
	smartphone    *ui.SVG
	terminalBox   *ui.SVG
	wrench        *ui.SVG
	brain         *ui.SVG
	listChecks    *ui.SVG
	listFilter    *ui.SVG
	pullRequest   *ui.SVG
	github        *ui.SVG
	gitlab        *ui.SVG
	alertCircle   *ui.SVG
	sparkles      *ui.SVG
	eyeOff        *ui.SVG
	gripVertical  *ui.SVG
	ellipsis      *ui.SVG
	ellipsisVert  *ui.SVG
	archive       *ui.SVG
	globe         *ui.SVG
	qrCode        *ui.SVG
	plugin        *ui.SVG
	layoutGrid    *ui.SVG
	listView      *ui.SVG
	overview      *ui.SVG
	scale         *ui.SVG
	cpu           *ui.SVG
	bot           *ui.SVG
	server        *ui.SVG
	radioSync     *ui.SVG
	monitor       *ui.SVG
	screenCast    *ui.SVG
	clock         *ui.SVG
	calendarClock *ui.SVG
	paperPlane    *ui.SVG
	keyboard      *ui.SVG
	atSign        *ui.SVG
	slashSquare   *ui.SVG
	mic           *ui.SVG
	chartLine     *ui.SVG
	megaphone     *ui.SVG
	activity      *ui.SVG
	kanban        *ui.SVG
	users         *ui.SVG
	layers        *ui.SVG
	plug          *ui.SVG
	paintbrush    *ui.SVG
	workflow      *ui.SVG
	// Unified rounded-square work-log / activity rail icon family.
	workTools    *ui.SVG
	workThinking *ui.SVG
	workRead     *ui.SVG
	workMcp      *ui.SVG
	workTerminal *ui.SVG
	workSearch   *ui.SVG
	workEdit     *ui.SVG
	workFind     *ui.SVG
	workWeb      *ui.SVG
	workDelete   *ui.SVG
	workPlan     *ui.SVG
	workSubagent *ui.SVG
	workStatus   *ui.SVG
	workVisual   *ui.SVG
}

var icons = loadIcons()

func mustSVG(src string) *ui.SVG {
	s, err := ui.ParseSVG([]byte(src))
	if err != nil {
		panic("mycodeui: invalid inline svg: " + err.Error())
	}
	return s
}

func svgIcon16(shapes string) *ui.SVG {
	return mustSVG(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
			shapes + `</svg>`,
	)
}

// svgIcon24 builds a precision 24x24 template icon on a unified optical keyline
// grid matching mytoken's 1.65pt SF-Symbols-grade stroke weight.
func svgIcon24(shapes string) *ui.SVG {
	return mustSVG(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` +
			shapes + `</svg>`,
	)
}

// workSquareIcon wraps a centered interior glyph inside the unified 17.6x17.6
// rounded-square frame (rx=4.2) so every work-log activity row shares identical
// outer silhouette, stroke weight, and optical size.
func workSquareIcon(inner string) *ui.SVG {
	return svgIcon24(`<rect x="3.2" y="3.2" width="17.6" height="17.6" rx="4.2"/>` + inner)
}

func loadIcons() iconSet {
	set := iconSet{
		pause:        svgIcon24(`<path d="M8.5 5.2v13.6M15.5 5.2v13.6" stroke-width="2.0"/>`),
		resume:       svgIcon24(`<path d="M7.0 5.0l11.6 7.0L7.0 19.0z"/>`),
		ellipsis:     mustSVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor"><circle cx="3.2" cy="8" r="1.35"/><circle cx="8" cy="8" r="1.35"/><circle cx="12.8" cy="8" r="1.35"/></svg>`),
		ellipsisVert: mustSVG(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor"><circle cx="8" cy="3.2" r="1.35"/><circle cx="8" cy="8" r="1.35"/><circle cx="8" cy="12.8" r="1.35"/></svg>`),
		archive:      svgIcon24(`<rect x="3.2" y="4.2" width="17.6" height="4.4" rx="1.2"/><path d="M4.8 8.6v9.2a2.0 2.0 0 0 0 2.0 2.0h10.4a2.0 2.0 0 0 0 2.0-2.0V8.6"/><path d="M9.6 12.8h4.8"/>`),

		chevronsOut: svgIcon16(`<path d="M5.2 6.2L8 3.6l2.8 2.6M5.2 9.8L8 12.4l2.8-2.6"/>`),
		chevronsIn:  svgIcon16(`<path d="M5.2 3.8L8 6.4l2.8-2.6M5.2 12.2L8 9.6l2.8 2.6"/>`),

		// MyCode Swirl Vortex multi-agent tri-petal emblem (pure flat cubic Beziers).
		logo:       mustSVG(`<svg viewBox="0 0 64 64" xmlns="http://www.w3.org/2000/svg"><rect width="64" height="64" rx="15" fill="#FFFFFF"/><path d="M27.71 27.90C24.75 26.91 22.43 24.59 21.44 21.63C20.46 18.67 20.92 15.42 22.69 12.85C24.47 10.29 27.35 8.71 30.46 8.58C33.58 8.46 36.57 9.82 38.54 12.23C40.51 14.65 41.22 17.86 40.47 20.89C40.52 23.71 39.86 26.36 38.49 28.83C38.33 29.47 37.92 30.00 37.34 30.32C36.77 30.63 36.10 30.69 35.48 30.49C33.03 29.19 30.44 28.32 27.71 27.90Z" fill="#111111"/><path d="M39.75 32.15C42.08 30.08 45.26 29.24 48.31 29.86C51.37 30.49 53.95 32.51 55.29 35.33C56.62 38.15 56.55 41.43 55.10 44.19C53.64 46.95 50.98 48.87 47.90 49.36C44.82 49.86 41.68 48.87 39.44 46.71C36.97 45.34 35.00 43.44 33.55 41.02C33.08 40.57 32.82 39.94 32.83 39.29C32.85 38.63 33.13 38.02 33.62 37.58C35.97 36.12 38.01 34.31 39.75 32.15Z" fill="#2563EB"/><path d="M30.04 40.45C30.67 43.51 29.82 46.68 27.75 49.01C25.68 51.35 22.63 52.57 19.52 52.32C16.41 52.06 13.60 50.36 11.94 47.72C10.28 45.08 9.95 41.82 11.06 38.90C12.18 35.99 14.59 33.77 17.59 32.91C20.01 31.45 22.64 30.69 25.46 30.65C26.09 30.47 26.76 30.56 27.32 30.89C27.88 31.23 28.27 31.79 28.40 32.43C28.50 35.19 29.05 37.87 30.04 40.45Z" fill="#52525B"/></svg>`),
		logoMono:   mustSVG(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path d="M10.11 10.13C8.83 9.70 7.82 8.70 7.39 7.41C6.96 6.13 7.16 4.72 7.93 3.60C8.70 2.49 9.95 1.81 11.30 1.75C12.66 1.70 13.95 2.29 14.81 3.34C15.66 4.39 15.97 5.78 15.64 7.09C15.67 8.32 15.38 9.47 14.79 10.54C14.72 10.81 14.54 11.05 14.29 11.18C14.04 11.32 13.75 11.35 13.48 11.26C12.42 10.69 11.30 10.32 10.11 10.13Z" fill="currentColor"/><path d="M15.33 11.98C16.35 11.08 17.72 10.71 19.05 10.98C20.37 11.25 21.49 12.13 22.07 13.36C22.65 14.58 22.62 16.00 21.99 17.20C21.36 18.40 20.20 19.23 18.87 19.44C17.53 19.66 16.17 19.23 15.20 18.29C14.12 17.70 13.27 16.88 12.64 15.83C12.44 15.63 12.33 15.36 12.33 15.07C12.34 14.79 12.46 14.52 12.67 14.33C13.69 13.70 14.58 12.91 15.33 11.98Z" fill="currentColor"/><path d="M11.12 15.58C11.39 16.90 11.02 18.28 10.13 19.29C9.23 20.30 7.91 20.84 6.56 20.73C5.21 20.62 3.99 19.88 3.27 18.73C2.55 17.59 2.41 16.17 2.89 14.91C3.37 13.64 4.42 12.68 5.72 12.30C6.77 11.67 7.91 11.35 9.13 11.32C9.41 11.25 9.70 11.29 9.94 11.43C10.18 11.58 10.35 11.82 10.41 12.10C10.45 13.30 10.69 14.46 11.12 15.58Z" fill="currentColor"/></svg>`),
		plus:       svgIcon24(`<path d="M12 4.8v14.4M4.8 12h14.4"/>`),
		minus:      svgIcon24(`<path d="M4.8 12h14.4"/>`),
		search:     svgIcon24(`<circle cx="10.8" cy="10.8" r="6.8"/><path d="M15.8 15.8l4.8 4.8"/>`),
		folder:     svgIcon24(`<path d="M3.2 6.6a2.2 2.2 0 0 1 2.2-2.2h4.2l2.0 2.4h7.0a2.2 2.2 0 0 1 2.2 2.2v8.4a2.2 2.2 0 0 1-2.2 2.2H5.4a2.2 2.2 0 0 1-2.2-2.2V6.6z"/>`),
		folderPlus: svgIcon24(`<path d="M3.2 6.6a2.2 2.2 0 0 1 2.2-2.2h4.2l2.0 2.4h7.0a2.2 2.2 0 0 1 2.2 2.2v8.4a2.2 2.2 0 0 1-2.2 2.2H5.4a2.2 2.2 0 0 1-2.2-2.2V6.6z"/><path d="M12 10.6v5.2M9.4 13.2h5.2"/>`),
		branch:     svgIcon24(`<path d="M6.8 3.8v11.6"/><circle cx="17.2" cy="6.6" r="2.6"/><circle cx="6.8" cy="18.0" r="2.6"/><path d="M17.2 9.2a8.8 8.8 0 0 1-7.8 8.7"/>`),
		terminal:   svgIcon24(`<path d="M4.6 16.8l5.4-5.0-5.4-5.0M12.2 18.2h7.2"/>`),
		check:      svgIcon24(`<path d="M5.4 12.6l4.4 4.4L18.8 7.4" stroke-width="1.8"/>`),
		unreadDot:  mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="12" r="5"/></svg>`),
		hand:       svgIcon24(`<path d="M17.6 11.2V6.4a1.8 1.8 0 0 0-3.6 0v3.8"/><path d="M14.0 10.2V4.6a1.8 1.8 0 0 0-3.6 0v5.6"/><path d="M10.4 10.6V6.4a1.8 1.8 0 0 0-3.6 0v7.4"/><path d="M17.6 8.4a1.8 1.8 0 1 1 3.6 0v5.8a7.4 7.4 0 0 1-7.4 7.4h-1.8c-2.6 0-4.2-.8-5.6-2.2l-3.2-3.2a1.8 1.8 0 0 1 2.5-2.5l1.1 1.1"/>`),
		chevronD:   svgIcon16(`<path d="M4.2 6.2L8 10l3.8-3.8"/>`),
		chevronL:   svgIcon16(`<path d="M10 3.5L5.5 8l4.5 4.5"/>`),
		chevronR:   svgIcon16(`<path d="M6 3.5L10.5 8 6 12.5"/>`),
		file:       svgIcon24(`<path d="M6.4 3.2h7.4l4.8 4.8v10.8a2.0 2.0 0 0 1-2.0 2.0H6.4a2.0 2.0 0 0 1-2.0-2.0V5.2a2.0 2.0 0 0 1 2.0-2.0z"/><path d="M13.6 3.2v4.8h5.0M8.2 12.2h7.6M8.2 15.8h5.4"/>`),
		fileCode:   svgIcon24(`<path d="M6.4 3.2h7.4l4.8 4.8v10.8a2.0 2.0 0 0 1-2.0 2.0H6.4a2.0 2.0 0 0 1-2.0-2.0V5.2a2.0 2.0 0 0 1 2.0-2.0z"/><path d="M13.6 3.2v4.8h5.0M10.2 12.6L8.2 14.6l2.0 2.0M13.8 12.6l2.0 2.0-2.0 2.0"/>`),
		gitDiff:    svgIcon24(`<path d="M7.6 3.6v11.6"/><circle cx="16.4" cy="6.6" r="2.6"/><circle cx="7.6" cy="17.8" r="2.6"/><path d="M16.4 9.2C16.4 13.0 7.6 11.4 7.6 15.2"/>`),
		goal:       svgIcon24(`<circle cx="12" cy="12" r="8.8"/><circle cx="12" cy="12" r="5.2"/><circle cx="12" cy="12" r="1.8" fill="currentColor" stroke="none"/>`),
		paperclip:  svgIcon24(`<path d="M20.2 11.2l-8.4 8.4a5.4 5.4 0 0 1-7.6-7.6l8.0-8.0a3.6 3.6 0 1 1 5.1 5.1l-7.8 7.8a1.8 1.8 0 0 1-2.5-2.5l7.4-7.4"/>`),
		edit:       svgIcon24(`<path d="M12.4 19.6h7.6"/><path d="M16.2 4.4a2.1 2.1 0 1 1 3.0 3.0L8.0 18.6l-4.0 1.0 1.0-4.0L16.2 4.4z"/>`),
		squarePen:  svgIcon24(`<path d="M12.2 4.0H6.6a2.6 2.6 0 0 0-2.6 2.6v10.8a2.6 2.6 0 0 0 2.6 2.6h10.8a2.6 2.6 0 0 0 2.6-2.6v-5.6"/><path d="M17.7 3.7a1.84 1.84 0 0 1 2.6 2.6L12.3 14.3l-3.6 1.0 1.0-3.6L17.7 3.7z"/>`),
		send:       svgIcon24(`<path d="M12 18.8V5.2M6.2 11.0L12 5.2l5.8 5.8" stroke-width="1.95"/>`),
		closeX:     svgIcon24(`<path d="M6.4 6.4l11.2 11.2M17.6 6.4L6.4 17.6"/>`),
		sun:        svgIcon24(`<circle cx="12" cy="12" r="4.0"/><path d="M12 2.8v2.0M12 19.2v2.0M5.5 5.5l1.4 1.4M17.1 17.1l1.4 1.4M2.8 12h2.0M19.2 12h2.0M5.5 18.5l1.4-1.4M17.1 6.9l1.4-1.4"/>`),
		moon:       svgIcon24(`<path d="M20.2 13.0A8.4 8.4 0 1 1 11.0 3.8a6.6 6.6 0 0 0 9.2 9.2z"/>`),
		// Claude and Gemini color marks from LobeHub Icons.
		claude: mustSVG(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path d="M4.709 15.955l4.72-2.647.08-.23-.08-.128H9.2l-.79-.048-2.698-.073-2.339-.097-2.266-.122-.571-.121L0 11.784l.055-.352.48-.321.686.06 1.52.103 2.278.158 1.652.097 2.449.255h.389l.055-.157-.134-.098-.103-.097-2.358-1.596-2.552-1.688-1.336-.972-.724-.491-.364-.462-.158-1.008.656-.722.881.06.225.061.893.686 1.908 1.476 2.491 1.833.365.304.145-.103.019-.073-.164-.274-1.355-2.446-1.446-2.49-.644-1.032-.17-.619a2.97 2.97 0 01-.104-.729L6.283.134 6.696 0l.996.134.42.364.62 1.414 1.002 2.229 1.555 3.03.456.898.243.832.091.255h.158V9.01l.128-1.706.237-2.095.23-2.695.08-.76.376-.91.747-.492.584.28.48.685-.067.444-.286 1.851-.559 2.903-.364 1.942h.212l.243-.242.985-1.306 1.652-2.064.73-.82.85-.904.547-.431h1.033l.76 1.129-.34 1.166-1.064 1.347-.881 1.142-1.264 1.7-.79 1.36.073.11.188-.02 2.856-.606 1.543-.28 1.841-.315.833.388.091.395-.328.807-1.969.486-2.309.462-3.439.813-.042.03.049.061 1.549.146.662.036h1.622l3.02.225.79.522.474.638-.079.485-1.215.62-1.64-.389-3.829-.91-1.312-.329h-.182v.11l1.093 1.068 2.006 1.81 2.509 2.33.127.578-.322.455-.34-.049-2.205-1.657-.851-.747-1.926-1.62h-.128v.17l.444.649 2.345 3.521.122 1.08-.17.353-.608.213-.668-.122-1.374-1.925-1.415-2.167-1.143-1.943-.14.08-.674 7.254-.316.37-.729.28-.607-.461-.322-.747.322-1.476.389-1.924.315-1.53.286-1.9.17-.632-.012-.042-.14.018-1.434 1.967-2.18 2.945-1.726 1.845-.414.164-.717-.37.067-.662.401-.589 2.388-3.036 1.44-1.882.93-1.086-.006-.158h-.055L4.132 18.56l-1.13.146-.487-.456.061-.746.231-.243 1.908-1.312-.006.006z" fill="#D97757" fill-rule="nonzero"/></svg>`),
		gemini: mustSVG(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path d="M20.616 10.835a14.147 14.147 0 01-4.45-3.001 14.111 14.111 0 01-3.678-6.452.503.503 0 00-.975 0 14.134 14.134 0 01-3.679 6.452 14.155 14.155 0 01-4.45 3.001c-.65.28-1.318.505-2.002.678a.502.502 0 000 .975c.684.172 1.35.397 2.002.677a14.147 14.147 0 014.45 3.001 14.112 14.112 0 013.679 6.453.502.502 0 00.975 0c.172-.685.397-1.351.677-2.003a14.145 14.145 0 013.001-4.45 14.113 14.113 0 016.453-3.678.503.503 0 000-.975 13.245 13.245 0 01-2.003-.678z" fill="#3186FF"/><path d="M20.616 10.835a14.147 14.147 0 01-4.45-3.001 14.111 14.111 0 01-3.678-6.452.503.503 0 00-.975 0 14.134 14.134 0 01-3.679 6.452 14.155 14.155 0 01-4.45 3.001c-.65.28-1.318.505-2.002.678a.502.502 0 000 .975c.684.172 1.35.397 2.002.677a14.147 14.147 0 014.45 3.001 14.112 14.112 0 013.679 6.453.502.502 0 00.975 0c.172-.685.397-1.351.677-2.003a14.145 14.145 0 013.001-4.45 14.113 14.113 0 016.453-3.678.503.503 0 000-.975 13.245 13.245 0 01-2.003-.678z" fill="url(#gem-g0)"/><path d="M20.616 10.835a14.147 14.147 0 01-4.45-3.001 14.111 14.111 0 01-3.678-6.452.503.503 0 00-.975 0 14.134 14.134 0 01-3.679 6.452 14.155 14.155 0 01-4.45 3.001c-.65.28-1.318.505-2.002.678a.502.502 0 000 .975c.684.172 1.35.397 2.002.677a14.147 14.147 0 014.45 3.001 14.112 14.112 0 013.679 6.453.502.502 0 00.975 0c.172-.685.397-1.351.677-2.003a14.145 14.145 0 013.001-4.45 14.113 14.113 0 016.453-3.678.503.503 0 000-.975 13.245 13.245 0 01-2.003-.678z" fill="url(#gem-g1)"/><path d="M20.616 10.835a14.147 14.147 0 01-4.45-3.001 14.111 14.111 0 01-3.678-6.452.503.503 0 00-.975 0 14.134 14.134 0 01-3.679 6.452 14.155 14.155 0 01-4.45 3.001c-.65.28-1.318.505-2.002.678a.502.502 0 000 .975c.684.172 1.35.397 2.002.677a14.147 14.147 0 014.45 3.001 14.112 14.112 0 013.679 6.453.502.502 0 00.975 0c.172-.685.397-1.351.677-2.003a14.145 14.145 0 013.001-4.45 14.113 14.113 0 016.453-3.678.503.503 0 000-.975 13.245 13.245 0 01-2.003-.678z" fill="url(#gem-g2)"/><defs><linearGradient gradientUnits="userSpaceOnUse" id="gem-g0" x1="7" x2="11" y1="15.5" y2="12"><stop stop-color="#08B962"/><stop offset="1" stop-color="#08B962" stop-opacity="0"/></linearGradient><linearGradient gradientUnits="userSpaceOnUse" id="gem-g1" x1="8" x2="11.5" y1="5.5" y2="11"><stop stop-color="#F94543"/><stop offset="1" stop-color="#F94543" stop-opacity="0"/></linearGradient><linearGradient gradientUnits="userSpaceOnUse" id="gem-g2" x1="3.5" x2="17.5" y1="13.5" y2="12"><stop stop-color="#FABC12"/><stop offset=".46" stop-color="#FABC12" stop-opacity="0"/></linearGradient></defs></svg>`),
		// Uses the official LobeHub Antigravity arch silhouette with pure SVG radial
		// gradients instead of feGaussianBlur filters (which MyGo's SVG renderer omits).
		antigravity:   mustSVG(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z" fill="#3186FF"/><path d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z" fill="url(#agy-g0)"/><path d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z" fill="url(#agy-g1)"/><path d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z" fill="url(#agy-g2)"/><defs><radialGradient gradientUnits="userSpaceOnUse" id="agy-g0" cx="15.8" cy="4.2" r="9.5"><stop stop-color="#FC413D"/><stop offset="1" stop-color="#FC413D" stop-opacity="0"/></radialGradient><radialGradient gradientUnits="userSpaceOnUse" id="agy-g1" cx="9.2" cy="3.6" r="8.2"><stop stop-color="#FBBC04"/><stop offset="1" stop-color="#FBBC04" stop-opacity="0"/></radialGradient><radialGradient gradientUnits="userSpaceOnUse" id="agy-g2" cx="4.8" cy="11.4" r="9.2"><stop stop-color="#00B95C"/><stop offset="1" stop-color="#00B95C" stop-opacity="0"/></radialGradient></defs></svg>`),
		external:      svgIcon24(`<path d="M17.8 13.4v5.2a2.0 2.0 0 0 1-2.0 2.0H5.4a2.0 2.0 0 0 1-2.0-2.0V8.2a2.0 2.0 0 0 1 2.0-2.0h5.2"/><path d="M15.0 3.4h5.6v5.6M10.4 13.6L20.6 3.4"/>`),
		split:         svgIcon24(`<rect x="2.8" y="4.2" width="18.4" height="15.6" rx="3.0"/><path d="M12 4.2v15.6"/>`),
		chatIcon:      svgIcon24(`<path d="M4.2 6.8a2.6 2.6 0 0 1 2.6-2.6h10.4a2.6 2.6 0 0 1 2.6 2.6v6.8a2.6 2.6 0 0 1-2.6 2.6H8.8L4.2 19.6V6.8z"/><path d="M8.6 9.0h6.8M8.6 12.2h4.4"/>`),
		pin:           svgIcon24(`<path d="M12 16.8v4.4"/><path d="M9.0 10.8a2.0 2.0 0 0 1-1.1 1.8l-1.7.8a2.0 2.0 0 0 0-1.2 1.8v.8a.8.8 0 0 0 .8.8h12.4a.8.8 0 0 0 .8-.8v-.8a2.0 2.0 0 0 0-1.2-1.8l-1.7-.8a2.0 2.0 0 0 1-1.1-1.8V7.0a1.0 1.0 0 0 1 1.0-1.0 1.8 1.8 0 0 0 0-3.6H8.0a1.8 1.8 0 0 0 0 3.6 1.0 1.0 0 0 1 1.0 1.0v3.8z"/>`),
		copyIcon:      svgIcon16(`<rect x="5.5" y="5.5" width="7.5" height="7.5" rx="1.6"/><path d="M10.5 5.5V4.2A1.2 1.2 0 0 0 9.3 3H4.2A1.2 1.2 0 0 0 3 4.2v5.1a1.2 1.2 0 0 0 1.2 1.2h1.3"/>`),
		closeOthers:   svgIcon24(`<rect x="8.2" y="8.2" width="12.2" height="12.2" rx="2.4"/><path d="M5.6 15.8H4.8a1.8 1.8 0 0 1-1.8-1.8V4.8A1.8 1.8 0 0 1 4.8 3.0H14a1.8 1.8 0 0 1 1.8 1.8v.8"/><path d="M11.8 11.8l5.0 5.0M16.8 11.8l-5.0 5.0"/>`),
		arrowRight:    svgIcon24(`<path d="M5.2 12h13.6M13.2 6.4L18.8 12l-5.6 5.6"/>`),
		arrowLeft:     svgIcon24(`<path d="M18.8 12H5.2M10.8 6.4L5.2 12l5.6 5.6"/>`),
		arrowDown:     svgIcon24(`<path d="M12 5.2v13.6M6.4 13.2L12 18.8l5.6-5.6"/>`),
		arrowUp:       svgIcon24(`<path d="M12 18.8V5.2M6.4 10.8L12 5.2l5.6 5.6"/>`),
		noColor:       svgIcon24(`<circle cx="12" cy="12" r="8.6"/><path d="M6.0 6.0l12.0 12.0"/>`),
		settings:      svgIcon24(`<path d="M12.2 2.8h-0.4a1.84 1.84 0 0 0 -1.84 1.84v0.17a1.84 1.84 0 0 1 -0.92 1.59l-0.4 0.23a1.84 1.84 0 0 1 -1.84 0l-0.14 -0.07a1.84 1.84 0 0 0 -2.51 0.67l-0.2 0.35a1.84 1.84 0 0 0 0.67 2.51l0.14 0.09a1.84 1.84 0 0 1 0.92 1.58v0.47a1.84 1.84 0 0 1 -0.92 1.6l-0.14 0.08a1.84 1.84 0 0 0 -0.67 2.51l0.2 0.35a1.84 1.84 0 0 0 2.51 0.67l0.14 -0.07a1.84 1.84 0 0 1 1.84 0l0.4 0.23a1.84 1.84 0 0 1 0.92 1.59V19.36a1.84 1.84 0 0 0 1.84 1.84h0.4a1.84 1.84 0 0 0 1.84 -1.84v-0.17a1.84 1.84 0 0 1 0.92 -1.59l0.4 -0.23a1.84 1.84 0 0 1 1.84 0l0.14 0.07a1.84 1.84 0 0 0 2.51 -0.67l0.2 -0.36a1.84 1.84 0 0 0 -0.67 -2.51l-0.14 -0.07a1.84 1.84 0 0 1 -0.92 -1.6v-0.46a1.84 1.84 0 0 1 0.92 -1.6l0.14 -0.08a1.84 1.84 0 0 0 0.67 -2.51l-0.2 -0.35a1.84 1.84 0 0 0 -2.51 -0.67l-0.14 0.07a1.84 1.84 0 0 1 -1.84 0l-0.4 -0.23a1.84 1.84 0 0 1 -0.92 -1.59V4.64a1.84 1.84 0 0 0 -1.84 -1.84z"/><circle cx="12" cy="12" r="2.8"/>`),
		sliders:       svgIcon24(`<path d="M4.0 6.8h4.2M12.6 6.8h7.4M4.0 12.0h9.4M17.8 12.0h2.2M4.0 17.2h5.2M13.6 17.2h6.4"/><circle cx="10.4" cy="6.8" r="2.1"/><circle cx="15.6" cy="12.0" r="2.1"/><circle cx="11.4" cy="17.2" r="2.1"/>`),
		paletteIcon:   svgIcon24(`<path d="M12 3.4C7.2 3.4 3.4 7.2 3.4 12s3.8 8.6 8.6 8.6c1.5 0 2.4-.9 2.4-2.1 0-.6-.2-1.1-.6-1.5-.4-.4-.6-.9-.6-1.5 0-1.1.9-2.0 2.0-2.0h2.4c1.7 0 3.0-1.3 3.0-3.0 0-4.0-3.8-7.1-8.6-7.1z"/><circle cx="8.0" cy="10.8" r="1.0" fill="currentColor" stroke="none"/><circle cx="10.8" cy="7.6" r="1.0" fill="currentColor" stroke="none"/><circle cx="14.8" cy="8.2" r="1.0" fill="currentColor" stroke="none"/><circle cx="8.6" cy="14.8" r="1.0" fill="currentColor" stroke="none"/>`),
		bell:          svgIcon24(`<path d="M6.2 10.2a5.8 5.8 0 0 1 11.6 0c0 3.8 1.3 5.4 2.1 6.4H4.1c.8-1.0 2.1-2.6 2.1-6.4z"/><path d="M9.8 19.6a2.4 2.4 0 0 0 4.4 0"/>`),
		refresh:       svgIcon16(`<path d="M13 8a5 5 0 1 1-1.4-3.5M13 2.8v2.8h-2.8"/>`),
		gauge:         svgIcon24(`<path d="M4.6 17.6a8.8 8.8 0 1 1 14.8 0"/><path d="M12 14.2l3.8-4.4"/><circle cx="12" cy="14.2" r="1.4" fill="currentColor" stroke="none"/>`),
		shield:        svgIcon24(`<path d="M12 3.0L4.4 6.2v5.6c0 4.6 3.2 7.8 7.6 9.2 4.4-1.4 7.6-4.6 7.6-9.2V6.2L12 3.0z"/>`),
		info:          svgIcon24(`<circle cx="12" cy="12" r="9.0"/><path d="M12 10.8v5.4"/><circle cx="12" cy="7.6" r="0.9" fill="currentColor" stroke="none"/>`),
		stopSquare:    mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="6" width="12" height="12" rx="2.5"/></svg>`),
		trash:         svgIcon24(`<path d="M4.0 6.4h16.0M18.2 6.4l-.9 12.6a2.0 2.0 0 0 1-2.0 1.8H8.7a2.0 2.0 0 0 1-2.0-1.8L5.8 6.4"/><path d="M10.0 10.8v5.8M14.0 10.8v5.8M9.2 6.4V4.4a1.2 1.2 0 0 1 1.2-1.2h3.2a1.2 1.2 0 0 1 1.2 1.2v2.0"/>`),
		panelLeft:     svgIcon24(`<rect x="2.8" y="4.2" width="18.4" height="15.6" rx="3.0"/><path d="M8.8 4.2v15.6"/>`),
		panelRight:    svgIcon24(`<rect x="2.8" y="4.2" width="18.4" height="15.6" rx="3.0"/><path d="M15.2 4.2v15.6"/>`),
		panelBottom:   svgIcon24(`<rect x="2.8" y="4.2" width="18.4" height="15.6" rx="3.0"/><path d="M2.8 14.4h18.4"/>`),
		maximize:      svgIcon24(`<path d="M8.4 3.6H5.6a2.0 2.0 0 0 0-2.0 2.0v2.8M20.4 8.4V5.6a2.0 2.0 0 0 0-2.0-2.0h-2.8M3.6 15.6v2.8a2.0 2.0 0 0 0 2.0 2.0h2.8M15.6 20.4h2.8a2.0 2.0 0 0 0 2.0-2.0v-2.8"/>`),
		minimize:      svgIcon24(`<path d="M8.4 3.6v2.8a2.0 2.0 0 0 1-2.0 2.0H3.6M20.4 8.4h-2.8a2.0 2.0 0 0 1-2.0-2.0V3.6M3.6 15.6h2.8a2.0 2.0 0 0 1 2.0 2.0v2.8M15.6 20.4v-2.8a2.0 2.0 0 0 1 2.0-2.0h2.8"/>`),
		folderTree:    svgIcon24(`<path d="M19.6 10.0a1.2 1.2 0 0 0 1.2-1.2V6.2a1.2 1.2 0 0 0-1.2-1.2h-2.4a1.0 1.0 0 0 1-.8-.4l-.8-1.0a1.0 1.0 0 0 0-.8-.4h-1.8a1.2 1.2 0 0 0-1.2 1.2v4.4a1.2 1.2 0 0 0 1.2 1.2h6.6z"/><path d="M19.6 20.6a1.2 1.2 0 0 0 1.2-1.2v-2.6a1.2 1.2 0 0 0-1.2-1.2h-2.6a1.0 1.0 0 0 1-.8-.5l-.5-.9a1.0 1.0 0 0 0-.9-.5h-1.8a1.2 1.2 0 0 0-1.2 1.2v4.5a1.2 1.2 0 0 0 1.2 1.2h6.6z"/><path d="M3.6 5.2a2.0 2.0 0 0 0 2.0 2.0h2.8M3.6 3.4v12.4a2.0 2.0 0 0 0 2.0 2.0h2.8"/>`),
		smartphone:    svgIcon24(`<rect x="6.2" y="2.8" width="11.6" height="18.4" rx="2.6"/><circle cx="12" cy="17.8" r="0.9" fill="currentColor" stroke="none"/>`),
		terminalBox:   svgIcon24(`<rect x="2.8" y="4.2" width="18.4" height="15.6" rx="2.6"/><path d="M6.8 9.2L10.2 12l-3.4 2.8M12.4 14.8h4.8"/>`),
		wrench:        svgIcon24(`<path d="M14.6 6.4a1.0 1.0 0 0 0 0 1.4l1.6 1.6a1.0 1.0 0 0 0 1.4 0l3.4-3.4a5.6 5.6 0 0 1-7.4 7.4l-6.6 6.6a2.0 2.0 0 1 1-2.8-2.8l6.6-6.6a5.6 5.6 0 0 1 7.4-7.4l-3.6 3.2z"/>`),
		brain:         svgIcon24(`<path d="M12 4.2a4.0 4.0 0 0 0-3.8 2.8A3.4 3.4 0 0 0 4.4 10.4a3.4 3.4 0 0 0 1.2 2.6A3.6 3.6 0 0 0 7.6 19.2c1.8 0 3.2-1.0 4.4-2.2"/><path d="M12 4.2a4.0 4.0 0 0 1 3.8 2.8a3.4 3.4 0 0 1 3.8 3.4a3.4 3.4 0 0 1-1.2 2.6a3.6 3.6 0 0 1-2.0 6.2c-1.8 0-3.2-1.0-4.4-2.2"/><path d="M12 4.2v12.8"/><path d="M8.6 9.8h1.8M13.6 9.8h1.8M8.6 13.6h1.8M13.6 13.6h1.8"/>`),
		listChecks:    svgIcon24(`<path d="M3.6 7.4l2.0 2.0 3.8-3.8M3.6 16.6l2.0 2.0 3.8-3.8M12.6 6.6h7.8M12.6 12.0h7.8M12.6 17.4h7.8"/>`),
		listFilter:    svgIcon24(`<path d="M4.2 6.8h15.6M6.8 12.0h10.4M9.6 17.2h4.8"/>`),
		pullRequest:   svgIcon24(`<circle cx="6.8" cy="6.4" r="2.6"/><circle cx="17.2" cy="17.6" r="2.6"/><path d="M6.8 9.0v11.2M13.2 6.4h1.8a2.2 2.2 0 0 1 2.2 2.2v6.4"/>`),
		github:        mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor" xmlns="http://www.w3.org/2000/svg"><path d="M12 .297c-6.63 0-12 5.373-12 12 0 5.303 3.438 9.8 8.205 11.385.6.113.82-.258.82-.577 0-.285-.01-1.04-.015-2.04-3.338.724-4.042-1.61-4.042-1.61C4.422 18.07 3.633 17.7 3.633 17.7c-1.087-.744.084-.729.084-.729 1.205.084 1.838 1.236 1.838 1.236 1.07 1.835 2.809 1.305 3.495.998.108-.776.417-1.305.76-1.605-2.665-.3-5.466-1.332-5.466-5.93 0-1.31.465-2.38 1.235-3.22-.135-.303-.54-1.523.105-3.176 0 0 1.005-.322 3.3 1.23.96-.267 1.98-.399 3-.405 1.02.006 2.04.138 3 .405 2.28-1.552 3.285-1.23 3.285-1.23.645 1.653.24 2.873.12 3.176.765.84 1.23 1.91 1.23 3.22 0 4.61-2.805 5.625-5.475 5.92.42.36.81 1.096.81 2.22 0 1.606-.015 2.896-.015 3.286 0 .315.21.69.825.57C20.565 22.092 24 17.592 24 12.297c0-6.627-5.373-12-12-12"/></svg>`),
		gitlab:        mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor" xmlns="http://www.w3.org/2000/svg"><path d="M23.955 13.587l-1.342-4.135-2.664-8.189a.455.455 0 0 0-.867 0L16.418 9.45H7.582L4.918 1.263a.455.455 0 0 0-.867 0L1.386 9.45.044 13.587a.924.924 0 0 0 .331 1.023L12 23.054l11.625-8.443a.92.92 0 0 0 .33-1.024"/></svg>`),
		alertCircle:   svgIcon24(`<circle cx="12" cy="12" r="9.0"/><path d="M12 7.8v4.8"/><circle cx="12" cy="15.8" r="0.9" fill="currentColor" stroke="none"/>`),
		sparkles:      svgIcon24(`<path d="M12 3.4l1.9 5.3 5.3 1.9-5.3 1.9L12 17.8l-1.9-5.3-5.3-1.9 5.3-1.9L12 3.4z"/><path d="M18.6 15.2l.7 1.9 1.9.7-1.9.7-.7 1.9-.7-1.9-1.9-.7 1.9-.7.7-1.9z" fill="currentColor" stroke="none"/>`),
		eyeOff:        svgIcon24(`<path d="M3.6 3.6l16.8 16.8"/><path d="M10.4 6.2A9.2 9.2 0 0 1 12 6.0c5.0 0 8.6 4.4 9.2 6.0a11.4 11.4 0 0 1-2.5 3.4"/><path d="M6.4 8.2A11.8 11.8 0 0 0 2.8 12c.7 1.6 4.2 6.0 9.2 6.0 1.4 0 2.7-.3 3.9-.9"/><path d="M9.8 9.8a3.1 3.1 0 0 0 4.4 4.4"/>`),
		gripVertical:  mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor"><circle cx="9" cy="6" r="1.5"/><circle cx="9" cy="12" r="1.5"/><circle cx="9" cy="18" r="1.5"/><circle cx="15" cy="6" r="1.5"/><circle cx="15" cy="12" r="1.5"/><circle cx="15" cy="18" r="1.5"/></svg>`),
		globe:         svgIcon24(`<circle cx="12" cy="12" r="8.6"/><path d="M3.6 12h16.8"/><path d="M12 3.4c2.5 2.4 3.6 5.4 3.6 8.6s-1.1 6.2-3.6 8.6"/><path d="M12 3.4c-2.5 2.4-3.6 5.4-3.6 8.6s1.1 6.2 3.6 8.6"/>`),
		qrCode:        svgIcon24(`<rect x="3.4" y="3.4" width="6.6" height="6.6" rx="1.2"/><rect x="14.0" y="3.4" width="6.6" height="6.6" rx="1.2"/><rect x="3.4" y="14.0" width="6.6" height="6.6" rx="1.2"/><path d="M14.0 14.0h2.8v2.8h-2.8zM20.6 14.0h-1.0M20.6 20.6h-3.8v-1.0M14.0 20.6v-1.0"/>`),
		plugin:        svgIcon24(`<rect x="3.2" y="3.2" width="7.2" height="7.2" rx="1.8"/><path d="M16.1 3.7a1.05 1.05 0 0 1 1.8 0l2.8 4.9a1.05 1.05 0 0 1-.9 1.6h-5.6a1.05 1.05 0 0 1-.9-1.6l2.8-4.9z"/><path d="M4.2 14.3l5.2 5.2M9.4 14.3l-5.2 5.2"/><circle cx="17.0" cy="16.9" r="3.6"/>`),
		layoutGrid:    svgIcon24(`<rect x="3.4" y="3.4" width="7.0" height="7.0" rx="1.6"/><rect x="13.6" y="3.4" width="7.0" height="7.0" rx="1.6"/><rect x="3.4" y="13.6" width="7.0" height="7.0" rx="1.6"/><rect x="13.6" y="13.6" width="7.0" height="7.0" rx="1.6"/>`),
		listView:      svgIcon24(`<path d="M8.6 6.4h11.6M8.6 12.0h11.6M8.6 17.6h11.6"/><circle cx="4.6" cy="6.4" r="1.1" fill="currentColor" stroke="none"/><circle cx="4.6" cy="12.0" r="1.1" fill="currentColor" stroke="none"/><circle cx="4.6" cy="17.6" r="1.1" fill="currentColor" stroke="none"/>`),
		overview:      svgIcon24(`<rect x="3.4" y="3.8" width="17.2" height="16.4" rx="2.8"/><path d="M8.0 9.0h8.0M8.0 13.0h5.4M8.0 17.0h6.6"/>`),
		scale:         svgIcon24(`<path d="M12 3.8v16.4M7.4 20.2h9.2M4.8 7.6h14.4"/><path d="M6.4 7.6L3.6 14.0a3.0 3.0 0 0 0 5.6 0L6.4 7.6z"/><path d="M17.6 7.6l-2.8 6.4a3.0 3.0 0 0 0 5.6 0l-2.8-6.4z"/>`),
		cpu:           svgIcon24(`<rect x="6.4" y="6.4" width="11.2" height="11.2" rx="2.2"/><rect x="9.6" y="9.6" width="4.8" height="4.8" rx="0.8"/><path d="M9.5 3.2v3.2M14.5 3.2v3.2M9.5 17.6v3.2M14.5 17.6v3.2M3.2 9.5h3.2M3.2 14.5h3.2M17.6 9.5h3.2M17.6 14.5h3.2"/>`),
		bot:           svgIcon24(`<path d="M12 3.6v3.0M9.6 3.6h4.8"/><rect x="4.0" y="6.6" width="16.0" height="12.6" rx="3.4"/><path d="M2.2 11.4v3.2M21.8 11.4v3.2"/><circle cx="9.2" cy="12.9" r="1.2" fill="currentColor" stroke="none"/><circle cx="14.8" cy="12.9" r="1.2" fill="currentColor" stroke="none"/>`),
		server:        svgIcon24(`<rect x="3.2" y="3.8" width="17.6" height="6.8" rx="2.0"/><rect x="3.2" y="13.4" width="17.6" height="6.8" rx="2.0"/><circle cx="6.8" cy="7.2" r="1.0" fill="currentColor" stroke="none"/><circle cx="6.8" cy="16.8" r="1.0" fill="currentColor" stroke="none"/><path d="M10.4 7.2h6.8M10.4 16.8h6.8"/>`),
		radioSync:     svgIcon24(`<circle cx="12" cy="12" r="2.0" fill="currentColor" stroke="none"/><path d="M8.3 8.3a5.2 5.2 0 0 0 0 7.4M15.7 8.3a5.2 5.2 0 0 1 0 7.4"/><path d="M5.3 5.3a9.5 9.5 0 0 0 0 13.4M18.7 5.3a9.5 9.5 0 0 1 0 13.4"/>`),
		screenCast:    svgIcon24(`<path d="M2.8,8 V6.6 A2.4,2.4 0 0,1 5.2,4.2 H18.8 A2.4,2.4 0 0,1 21.2,6.6 V17.4 A2.4,2.4 0 0,1 18.8,19.8 H15 M2.8,11.4 A8.4,8.4 0 0,1 11.2,19.8 M2.8,15.4 A4.4,4.4 0 0,1 7.2,19.8"/><circle cx="3.3" cy="19.3" r="1.25" fill="currentColor" stroke="none"/>`),
		monitor:       svgIcon24(`<rect x="3.0" y="4.0" width="18.0" height="12.4" rx="2.4"/><path d="M8.4 20.0h7.2M12 16.4v3.6"/>`),
		clock:         svgIcon24(`<circle cx="12" cy="12" r="8.6"/><path d="M12 7.2v5.0l3.4 2.0"/>`),
		calendarClock: svgIcon24(`<path d="M8.0 3.0v3.0M16.0 3.0v3.0"/><path d="M20.2 10.6V6.8a2.2 2.2 0 0 0-2.2-2.2H6.0a2.2 2.2 0 0 0-2.2 2.2v11.0a2.2 2.2 0 0 0 2.2 2.2h4.2"/><path d="M3.8 9.2h16.4"/><circle cx="16.4" cy="16.4" r="4.4"/><path d="M16.4 14.3v2.1l1.5 1.0"/>`),
		paperPlane:    svgIcon24(`<path d="M20.4 3.6L10.4 13.6"/><path d="M20.4 3.6l-6.2 16.8-3.8-6.8-6.8-3.8L20.4 3.6z"/>`),
		keyboard:      svgIcon24(`<rect x="2.6" y="5.2" width="18.8" height="13.6" rx="2.6"/><path d="M6.2 9.4h1.6M10.0 9.4h1.6M13.8 9.4h1.6M17.4 9.4h.4M6.2 12.6h1.6M10.0 12.6h1.6M13.8 12.6h1.6M17.4 12.6h.4M8.0 15.6h8.0"/>`),
		atSign:        svgIcon24(`<circle cx="12" cy="12" r="3.6"/><path d="M15.6 8.4v4.4a2.4 2.4 0 0 0 4.8 0V12a8.4 8.4 0 1 0-3.4 6.7"/>`),
		slashSquare:   svgIcon24(`<rect x="3.8" y="3.8" width="16.4" height="16.4" rx="3.2"/><path d="M9.6 15.6l4.8-7.2"/>`),
		mic:           svgIcon24(`<rect x="9.0" y="3.2" width="6.0" height="10.8" rx="3.0"/><path d="M5.6 11.4a6.4 6.4 0 0 0 12.8 0M12 17.8v3.0M8.8 20.8h6.4"/>`),
		chartLine:     svgIcon24(`<path d="M3.6 4.4v14.0a1.6 1.6 0 0 0 1.6 1.6h15.2"/><path d="M7.2 14.6l3.8-4.2 3.4 2.8 5.2-6.2"/>`),
		megaphone:     svgIcon24(`<path d="M3.2 11.2a2.0 2.0 0 0 1 2.0-2.0h2.0l9.6-4.4a1.0 1.0 0 0 1 1.4.9v12.6a1.0 1.0 0 0 1-1.4.9l-9.6-4.4H5.2a2.0 2.0 0 0 1-2.0-2.0z"/><path d="M7.2 14.8l1.2 4.6a1.2 1.2 0 0 0 1.2.9h1.0a1.0 1.0 0 0 0 1.0-1.3l-.8-3.0"/><path d="M20.6 9.4a4.2 4.2 0 0 1 0 5.2"/>`),
		activity:      svgIcon24(`<path d="M2.8 12.0h4.0l2.6-7.2 5.2 14.4 2.6-7.2h4.0"/>`),
		kanban:        svgIcon24(`<rect x="3.2" y="3.6" width="17.6" height="16.8" rx="2.6"/><path d="M8.0 7.6v8.8M12.0 7.6v5.2M16.0 7.6v7.0"/>`),
		users:         svgIcon24(`<circle cx="9.2" cy="8.2" r="3.4"/><path d="M3.2 19.6v-1.2a4.6 4.6 0 0 1 4.6-4.6h2.8a4.6 4.6 0 0 1 4.6 4.6v1.2"/><path d="M15.4 5.2a3.2 3.2 0 0 1 0 6.0"/><path d="M17.2 14.0a4.4 4.4 0 0 1 3.6 4.3v1.3"/>`),
		layers:        svgIcon24(`<path d="M12.0 3.6L3.4 8.2l8.6 4.6 8.6-4.6L12.0 3.6z"/><path d="M3.4 12.2l8.6 4.6 8.6-4.6"/><path d="M3.4 16.0l8.6 4.6 8.6-4.6"/>`),
		plug:          svgIcon24(`<path d="M9.0 3.6v4.0M15.0 3.6v4.0"/><path d="M6.0 7.6h12.0v3.6a6.0 6.0 0 0 1-12.0 0V7.6z"/><path d="M12.0 17.2v3.6"/>`),
		paintbrush:    svgIcon24(`<path d="M18.4 2.8a2.12 2.12 0 1 1 3.0 3.0L12.6 14.6a2.4 2.4 0 0 1-1.1.6l-2.6.7.7-2.6a2.4 2.4 0 0 1 .6-1.1L18.4 2.8z"/><path d="M9.6 14.4c-1.8-.3-3.5.7-4.0 2.5-.3 1.1-.8 2.1-2.0 2.7 1.7.8 3.9.9 5.5-.1 1.3-.8 2.0-2.3 1.7-3.9"/>`),
		workflow:      svgIcon24(`<rect x="3.2" y="3.2" width="7.2" height="7.2" rx="1.8"/><path d="M6.8 10.4v4.6a2.2 2.2 0 0 0 2.2 2.2h4.6"/><rect x="13.6" y="13.6" width="7.2" height="7.2" rx="1.8"/>`),

		// Unified rounded-square work-log icon family (shared 1:1 with Android & iOS).
		workTools:    workSquareIcon(`<path d="M7.2 9.4h9.6M13.6 7.8v3.2M7.2 14.6h9.6M10.4 13.0v3.2"/>`),
		workThinking: workSquareIcon(`<path d="M12.0 7.2C12.5 10.4 13.6 11.5 16.8 12.0C13.6 12.5 12.5 13.6 12.0 16.8C11.5 13.6 10.4 12.5 7.2 12.0C10.4 11.5 11.5 10.4 12.0 7.2Z"/>`),
		workRead:     workSquareIcon(`<path d="M7.6 8.8h8.8M7.6 12.0h8.8M7.6 15.2h5.4"/>`),
		workMcp:      workSquareIcon(`<path d="M9.8 7.2v2.8M14.2 7.2v2.8"/><path d="M8.4 10.0h7.2v1.4a3.6 3.6 0 0 1-7.2 0V10.0z"/><path d="M12.0 15.0v2.0"/>`),
		workTerminal: workSquareIcon(`<path d="M7.8 9.2L10.8 12.0L7.8 14.8M12.6 14.8h3.8"/>`),
		workSearch:   workSquareIcon(`<circle cx="11.0" cy="11.0" r="3.1"/><path d="M13.4 13.4l3.0 3.0"/>`),
		workEdit:     workSquareIcon(`<path d="M14.2 7.6l2.2 2.2-6.2 6.2H8.0v-2.2z"/>`),
		workFind:     workSquareIcon(`<path d="M7.4 9.2h3.2l1.2 1.4h4.8v5.0H7.4z"/>`),
		workWeb:      workSquareIcon(`<circle cx="12.0" cy="12.0" r="4.4"/><path d="M7.6 12.0h8.8M12.0 7.6v8.8"/>`),
		workDelete:   workSquareIcon(`<path d="M8.8 8.8l6.4 6.4M15.2 8.8l-6.4 6.4"/>`),
		workPlan:     workSquareIcon(`<path d="M8.2 12.2l2.6 2.6 5.2-5.4"/>`),
		workSubagent: workSquareIcon(`<path d="M8.6 7.8v8.4M8.6 12.0h7.0M13.0 9.4l2.6 2.6-2.6 2.6"/>`),
		workStatus:   workSquareIcon(`<circle cx="12.0" cy="8.6" r="1.05" fill="currentColor" stroke="none"/><path d="M12.0 11.4v4.6"/>`),
		workVisual:   workSquareIcon(`<path d="M7.4 15.2l2.5-2.9 1.9 1.9 1.8-2.1 3.0 3.1"/><circle cx="9.6" cy="9.4" r="1.0" fill="currentColor" stroke="none"/>`),
	}
	registerIconHoverMotions(set)
	return set
}

// registerIconHoverMotions attaches semantic GroupHover micro-animations (0%
// idle CPU, critically damped spring) to MyCode's clickable vector icons,
// inspired by MyMail's tactile icon physics (gear 45°, +/× 90°, pen -8°, etc.).
func registerIconHoverMotions(ic iconSet) {
	// Rotational / mechanical cues
	components.RegisterIconHoverMotion(ic.settings, components.IconHoverRotate(45, 1.06))
	components.RegisterIconHoverMotion(ic.plus, components.IconHoverRotate(90, 1.06))
	components.RegisterIconHoverMotion(ic.closeX, components.IconHoverRotate(90, 1.06))
	components.RegisterIconHoverMotion(ic.refresh, components.IconHoverRotate(45, 1.06))
	components.RegisterIconHoverMotion(ic.sun, components.IconHoverRotate(30, 1.08))
	components.RegisterIconHoverMotion(ic.moon, components.IconHoverRotate(-14, 1.08))
	components.RegisterIconHoverMotion(ic.sparkles, components.IconHoverRotate(15, 1.10))
	components.RegisterIconHoverMotion(ic.edit, components.IconHoverRotate(-8, 1.08))
	components.RegisterIconHoverMotion(ic.squarePen, components.IconHoverRotate(-8, 1.08))
	components.RegisterIconHoverMotion(ic.search, components.IconHoverRotate(-10, 1.08))
	components.RegisterIconHoverMotion(ic.trash, components.IconHoverRotate(-10, 1.08))
	components.RegisterIconHoverMotion(ic.mic, components.IconHoverRotate(-8, 1.08))
	components.RegisterIconHoverMotion(ic.pin, components.IconHoverRotate(-14, 1.08))
	components.RegisterIconHoverMotion(ic.bell, components.IconHoverRotate(12, 1.08))
	components.RegisterIconHoverMotion(ic.megaphone, components.IconHoverRotate(-10, 1.08))
	components.RegisterIconHoverMotion(ic.gauge, components.IconHoverRotate(12, 1.08))
	components.RegisterIconHoverMotion(ic.wrench, components.IconHoverRotate(-18, 1.08))
	components.RegisterIconHoverMotion(ic.paperclip, components.IconHoverRotate(-12, 1.08))
	components.RegisterIconHoverMotion(ic.plugin, components.IconHoverRotate(10, 1.08))
	components.RegisterIconHoverMotion(ic.paletteIcon, components.IconHoverRotate(-10, 1.08))
	components.RegisterIconHoverMotion(ic.paintbrush, components.IconHoverRotate(-12, 1.08))
	components.RegisterIconHoverMotion(ic.clock, components.IconHoverRotate(18, 1.06))
	components.RegisterIconHoverMotion(ic.atSign, components.IconHoverRotate(12, 1.08))

	// Directional / kinetic cues
	components.RegisterIconHoverMotion(ic.send, components.IconHoverNudge(0, -1.5, 1.08))
	components.RegisterIconHoverMotion(ic.arrowUp, components.IconHoverNudge(0, -1.5, 1.08))
	components.RegisterIconHoverMotion(ic.arrowDown, components.IconHoverNudge(0, 1.5, 1.08))
	components.RegisterIconHoverMotion(ic.arrowLeft, components.IconHoverNudge(-2, 0, 1.06))
	components.RegisterIconHoverMotion(ic.chevronL, components.IconHoverNudge(-2, 0, 1.06))
	components.RegisterIconHoverMotion(ic.arrowRight, components.IconHoverNudge(2, 0, 1.06))
	components.RegisterIconHoverMotion(ic.chevronR, components.IconHoverNudge(2, 0, 1.06))
	components.RegisterIconHoverMotion(ic.external, components.IconHoverNudge(1.5, -1.5, 1.06))
	components.RegisterIconHoverMotion(ic.paperPlane, components.IconHoverNudge(1.5, -1.5, 1.08))
	components.RegisterIconHoverMotion(ic.panelLeft, components.IconHoverNudge(-1.5, 0, 1.06))
	components.RegisterIconHoverMotion(ic.panelRight, components.IconHoverNudge(1.5, 0, 1.06))
	components.RegisterIconHoverMotion(ic.panelBottom, components.IconHoverNudge(0, 1.5, 1.06))
	components.RegisterIconHoverMotion(ic.copyIcon, components.IconHoverNudge(0, -1, 1.08))
	components.RegisterIconHoverMotion(ic.chartLine, components.IconHoverNudge(0, -1, 1.08))
	components.RegisterIconHoverMotion(ic.folderPlus, components.IconHoverNudge(0, -1, 1.08))

	// Scale / depth cues
	components.RegisterIconHoverMotion(ic.maximize, components.IconHoverScale(1.12))
	components.RegisterIconHoverMotion(ic.chevronsOut, components.IconHoverScale(1.12))
	components.RegisterIconHoverMotion(ic.minimize, components.IconHoverScale(0.90))
	components.RegisterIconHoverMotion(ic.chevronsIn, components.IconHoverScale(0.90))
	components.RegisterIconHoverMotion(ic.overview, components.IconHoverScale(1.09))
	components.RegisterIconHoverMotion(ic.listFilter, components.IconHoverScale(1.09))
	components.RegisterIconHoverMotion(ic.sliders, components.IconHoverScale(1.09))
	components.RegisterIconHoverMotion(ic.ellipsisVert, components.IconHoverScale(1.10))
	components.RegisterIconHoverMotion(ic.ellipsis, components.IconHoverScale(1.10))
	components.RegisterIconHoverMotion(ic.stopSquare, components.IconHoverScale(1.08))
	components.RegisterIconHoverMotion(ic.calendarClock, components.IconHoverScale(1.08))
	components.RegisterIconHoverMotion(ic.activity, components.IconHoverScale(1.09))
	for _, wic := range []*ui.SVG{
		ic.workTools, ic.workThinking, ic.workRead, ic.workMcp, ic.workTerminal,
		ic.workSearch, ic.workEdit, ic.workFind, ic.workWeb, ic.workDelete,
		ic.workPlan, ic.workSubagent, ic.workStatus, ic.workVisual,
	} {
		components.RegisterIconHoverMotion(wic, components.IconHoverScale(1.08))
	}
	components.RegisterIconHoverMotion(ic.kanban, components.IconHoverScale(1.08))
	components.RegisterIconHoverMotion(ic.users, components.IconHoverScale(1.08))
	components.RegisterIconHoverMotion(ic.layers, components.IconHoverScale(1.08))
	components.RegisterIconHoverMotion(ic.plug, components.IconHoverScale(1.08))
}

//go:embed brands/*.svg
var brandAssets embed.FS

var providerIcons = map[Provider]*ui.SVG{
	ProviderClaude:      icons.claude,
	ProviderCodex:       loadBrandSVG("codex"),
	ProviderAntigravity: icons.antigravity,
	ProviderOpenCode:    loadBrandSVG("opencode"),
	ProviderHermes:      loadBrandSVG("hermesagent"),
	ProviderZCode:       loadBrandSVG("zcode"),
	ProviderPi:          loadBrandSVG("pi"),
	ProviderGrok:        loadBrandSVG("grok"),
	ProviderMiMoCode:    loadBrandSVG("xiaomimimo"),
	ProviderKimi:        loadBrandSVG("kimi-color"),
	ProviderDSH:         loadBrandSVG("dsh"),
	ProviderDroid:       loadBrandSVG("droid"),
	ProviderOhMyPi:      loadBrandSVG("ohmypi"),
	ProviderCodeBuddy:   loadBrandSVG("codebuddy-color"),
	ProviderCursor:      loadBrandSVG("cursor"),
	ProviderCopilot:     loadBrandSVG("githubcopilot"),
	ProviderQwen:        loadBrandSVG("qwen"),
	ProviderKiro:        loadBrandSVG("kiro"),
	ProviderCline:       loadBrandSVG("cline"),
}

func loadBrandSVG(name string) *ui.SVG {
	data, err := brandAssets.ReadFile("brands/" + name + ".svg")
	if err != nil {
		panic(err)
	}
	return ui.MustParseSVG(data)
}

var (
	dynamicBrandSVGsMu sync.RWMutex
	dynamicBrandSVGs   = map[string]*ui.SVG{}
)

func cachedDynamicBrandSVG(raw string) *ui.SVG {
	src := strings.TrimSpace(raw)
	if src == "" {
		return nil
	}
	dynamicBrandSVGsMu.RLock()
	if cached, ok := dynamicBrandSVGs[src]; ok {
		dynamicBrandSVGsMu.RUnlock()
		return cached
	}
	dynamicBrandSVGsMu.RUnlock()

	parsed, err := ui.ParseSVG([]byte(src))
	if err != nil {
		return nil
	}
	dynamicBrandSVGsMu.Lock()
	dynamicBrandSVGs[src] = parsed
	dynamicBrandSVGsMu.Unlock()
	return parsed
}

func providerIconWithRegistry(reg *agent.ProviderRegistry, p Provider) *ui.SVG {
	if icon := providerIcons[p]; icon != nil {
		return icon
	}
	if reg != nil {
		if prov, ok := reg.Get(agent.Provider(p)); ok {
			if icon := cachedDynamicBrandSVG(prov.Descriptor().BrandSVG); icon != nil {
				return icon
			}
		}
	}
	return icons.terminal
}

func providerIcon(p Provider) *ui.SVG {
	return providerIconWithRegistry(agent.DefaultRegistry(), p)
}

func providerColor(p Provider, pal components.Palette) style.Color {
	switch p {
	case ProviderAntigravity:
		return pal.GeminiBrand
	case ProviderClaude:
		return pal.ClaudeBrand
	default:
		return pal.Text
	}
}

func modelIconAndColorWithRegistry(reg *agent.ProviderRegistry, iconKind string, pal components.Palette) (*ui.SVG, style.Color) {
	if iconKind == "gemini" {
		return icons.gemini, pal.GeminiBrand
	}
	p := Provider(iconKind)
	if icon := providerIcons[p]; icon != nil {
		return icon, providerColor(p, pal)
	}
	if reg != nil {
		if prov, ok := reg.Get(agent.Provider(p)); ok {
			if icon := cachedDynamicBrandSVG(prov.Descriptor().BrandSVG); icon != nil {
				return icon, providerColor(p, pal)
			}
		}
	}
	return icons.antigravity, pal.GeminiBrand
}

func modelIconAndColor(iconKind string, pal components.Palette) (*ui.SVG, style.Color) {
	return modelIconAndColorWithRegistry(agent.DefaultRegistry(), iconKind, pal)
}

func (a *App) modelIconAndColor(iconKind string, pal components.Palette) (*ui.SVG, style.Color) {
	return modelIconAndColorWithRegistry(a.providerRegistry(), iconKind, pal)
}

// renderBrandIcon draws a vendor or model logo SVG in its native brand colors
// and gradients via ui.Image. Monochrome marks using currentColor
// inherit fallbackColor so they stay crisp in both Light and Dark themes.
func renderBrandIcon(icon *ui.SVG, size float32, fallbackColor style.Color) {
	if icon == nil {
		return
	}
	ui.Image(icon).Style(style.Width(size), style.Height(size), style.TextColor(fallbackColor), style.NoShrink(true))
}

func renderProviderIcon(p Provider, size float32, pal components.Palette) {
	renderBrandIcon(providerIcon(p), size, providerColor(p, pal))
}

func (a *App) renderProviderIcon(p Provider, size float32, pal components.Palette) {
	renderBrandIcon(providerIconWithRegistry(a.providerRegistry(), p), size, providerColor(p, pal))
}

// brandGhostButton mirrors components.GhostButton for model selector triggers
// while rendering the leading provider mark in full native SVG colors.
func brandGhostButtonWithRegistry(reg *agent.ProviderRegistry, pal components.Palette, label string, p Provider, active bool) ui.Element {
	fg := pal.TextSecondary
	attrs := []style.Attr{
		style.Padding(5, 9),
		style.Radius(components.RadiusControl),
		style.Gap(6),
		style.Align(style.Center),
		style.Cursor(style.CursorPointer),
		components.HoverTransition,
	}
	if active {
		fg = pal.Text
		attrs = append(attrs, style.Background(pal.SurfaceActive), style.TextColor(fg))
	} else {
		attrs = append(attrs, style.TextColor(fg), style.Hover(style.Background(pal.SurfaceHover), style.TextColor(pal.Text)))
	}
	btn := ui.ButtonBase().Label(label).Style(attrs...)
	btn.Children(func() {
		renderBrandIcon(providerIconWithRegistry(reg, p), 13, providerColor(p, pal))
		if label != "" {
			w := components.WeightRegular
			if active {
				w = components.WeightMedium
			}
			ui.Text(label).Style(style.FontSize(12), style.FontWeight(w), style.SingleLine(true))
		}
	})
	return btn
}

func brandGhostButton(pal components.Palette, label string, p Provider, active bool) ui.Element {
	return brandGhostButtonWithRegistry(agent.DefaultRegistry(), pal, label, p, active)
}

func (a *App) brandGhostButton(pal components.Palette, label string, p Provider, active bool) ui.Element {
	return brandGhostButtonWithRegistry(a.providerRegistry(), pal, label, p, active)
}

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
	logo         *ui.SVG
	logoMono     *ui.SVG
	plus         *ui.SVG
	minus        *ui.SVG
	search       *ui.SVG
	folder       *ui.SVG
	branch       *ui.SVG
	terminal     *ui.SVG
	check        *ui.SVG
	unreadDot    *ui.SVG
	hand         *ui.SVG
	chevronD     *ui.SVG
	chevronL     *ui.SVG
	chevronR     *ui.SVG
	chevronsOut  *ui.SVG
	chevronsIn   *ui.SVG
	file         *ui.SVG
	fileCode     *ui.SVG
	goal         *ui.SVG
	pause        *ui.SVG
	resume       *ui.SVG
	paperclip    *ui.SVG
	edit         *ui.SVG
	send         *ui.SVG
	closeX       *ui.SVG
	sun          *ui.SVG
	moon         *ui.SVG
	claude       *ui.SVG
	gemini       *ui.SVG
	antigravity  *ui.SVG
	external     *ui.SVG
	split        *ui.SVG
	chatIcon     *ui.SVG
	pin          *ui.SVG
	copyIcon     *ui.SVG
	closeOthers  *ui.SVG
	arrowRight   *ui.SVG
	arrowLeft    *ui.SVG
	arrowDown    *ui.SVG
	arrowUp      *ui.SVG
	noColor      *ui.SVG
	settings     *ui.SVG
	sliders      *ui.SVG
	paletteIcon  *ui.SVG
	bell         *ui.SVG
	refresh      *ui.SVG
	gauge        *ui.SVG
	shield       *ui.SVG
	info         *ui.SVG
	stopSquare   *ui.SVG
	trash        *ui.SVG
	panelLeft    *ui.SVG
	wrench       *ui.SVG
	brain        *ui.SVG
	listChecks   *ui.SVG
	pullRequest  *ui.SVG
	github       *ui.SVG
	gitlab       *ui.SVG
	alertCircle  *ui.SVG
	sparkles     *ui.SVG
	eyeOff       *ui.SVG
	gripVertical *ui.SVG
	ellipsis     *ui.SVG
	globe        *ui.SVG
	qrCode       *ui.SVG
}

var icons = loadIcons()

func mustSVG(src string) *ui.SVG {
	s, err := ui.ParseSVG([]byte(src))
	if err != nil {
		panic("mycodeui: invalid inline svg: " + err.Error())
	}
	return s
}

func loadIcons() iconSet {
	return iconSet{
		pause:    mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round"><path d="M8 5v14M16 5v14"/></svg>`),
		resume:   mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"><path d="M6 4l13 8-13 8z"/></svg>`),
		ellipsis: mustSVG(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg" fill="currentColor"><circle cx="5" cy="12" r="1.8"/><circle cx="12" cy="12" r="1.8"/><circle cx="19" cy="12" r="1.8"/></svg>`),

		chevronsOut: mustSVG(`<svg viewBox="-6 -6 36 36" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><path d="m6 9 6-6 6 6m-12 6 6 6 6-6"/></svg>`),
		chevronsIn:  mustSVG(`<svg viewBox="-6 -6 36 36" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><path d="m6 3 6 6 6-6m-12 18 6-6 6 6"/></svg>`),

		// MyCode Swirl Vortex multi-agent tri-petal emblem (pure flat cubic Beziers).
		logo:      mustSVG(`<svg viewBox="0 0 64 64" xmlns="http://www.w3.org/2000/svg"><rect width="64" height="64" rx="15" fill="#FFFFFF"/><path d="M27.71 27.90C24.75 26.91 22.43 24.59 21.44 21.63C20.46 18.67 20.92 15.42 22.69 12.85C24.47 10.29 27.35 8.71 30.46 8.58C33.58 8.46 36.57 9.82 38.54 12.23C40.51 14.65 41.22 17.86 40.47 20.89C40.52 23.71 39.86 26.36 38.49 28.83C38.33 29.47 37.92 30.00 37.34 30.32C36.77 30.63 36.10 30.69 35.48 30.49C33.03 29.19 30.44 28.32 27.71 27.90Z" fill="#111111"/><path d="M39.75 32.15C42.08 30.08 45.26 29.24 48.31 29.86C51.37 30.49 53.95 32.51 55.29 35.33C56.62 38.15 56.55 41.43 55.10 44.19C53.64 46.95 50.98 48.87 47.90 49.36C44.82 49.86 41.68 48.87 39.44 46.71C36.97 45.34 35.00 43.44 33.55 41.02C33.08 40.57 32.82 39.94 32.83 39.29C32.85 38.63 33.13 38.02 33.62 37.58C35.97 36.12 38.01 34.31 39.75 32.15Z" fill="#2563EB"/><path d="M30.04 40.45C30.67 43.51 29.82 46.68 27.75 49.01C25.68 51.35 22.63 52.57 19.52 52.32C16.41 52.06 13.60 50.36 11.94 47.72C10.28 45.08 9.95 41.82 11.06 38.90C12.18 35.99 14.59 33.77 17.59 32.91C20.01 31.45 22.64 30.69 25.46 30.65C26.09 30.47 26.76 30.56 27.32 30.89C27.88 31.23 28.27 31.79 28.40 32.43C28.50 35.19 29.05 37.87 30.04 40.45Z" fill="#52525B"/></svg>`),
		logoMono:  mustSVG(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path d="M10.11 10.13C8.83 9.70 7.82 8.70 7.39 7.41C6.96 6.13 7.16 4.72 7.93 3.60C8.70 2.49 9.95 1.81 11.30 1.75C12.66 1.70 13.95 2.29 14.81 3.34C15.66 4.39 15.97 5.78 15.64 7.09C15.67 8.32 15.38 9.47 14.79 10.54C14.72 10.81 14.54 11.05 14.29 11.18C14.04 11.32 13.75 11.35 13.48 11.26C12.42 10.69 11.30 10.32 10.11 10.13Z" fill="currentColor"/><path d="M15.33 11.98C16.35 11.08 17.72 10.71 19.05 10.98C20.37 11.25 21.49 12.13 22.07 13.36C22.65 14.58 22.62 16.00 21.99 17.20C21.36 18.40 20.20 19.23 18.87 19.44C17.53 19.66 16.17 19.23 15.20 18.29C14.12 17.70 13.27 16.88 12.64 15.83C12.44 15.63 12.33 15.36 12.33 15.07C12.34 14.79 12.46 14.52 12.67 14.33C13.69 13.70 14.58 12.91 15.33 11.98Z" fill="currentColor"/><path d="M11.12 15.58C11.39 16.90 11.02 18.28 10.13 19.29C9.23 20.30 7.91 20.84 6.56 20.73C5.21 20.62 3.99 19.88 3.27 18.73C2.55 17.59 2.41 16.17 2.89 14.91C3.37 13.64 4.42 12.68 5.72 12.30C6.77 11.67 7.91 11.35 9.13 11.32C9.41 11.25 9.70 11.29 9.94 11.43C10.18 11.58 10.35 11.82 10.41 12.10C10.45 13.30 10.69 14.46 11.12 15.58Z" fill="currentColor"/></svg>`),
		plus:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><line x1="12" y1="5" x2="12" y2="19"/><line x1="5" y1="12" x2="19" y2="12"/></svg>`),
		minus:     mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><line x1="5" y1="12" x2="19" y2="12"/></svg>`),
		search:    mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="11" cy="11" r="8"/><line x1="21" y1="21" x2="16.65" y2="16.65"/></svg>`),
		folder:    mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/></svg>`),
		branch:    mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/></svg>`),
		terminal:  mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/></svg>`),
		check:     mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"/></svg>`),
		unreadDot: mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="12" r="5"/></svg>`),
		hand:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M18 11V6a2 2 0 0 0-4 0v4"/><path d="M14 10V4a2 2 0 0 0-4 0v6"/><path d="M10 10.5V6a2 2 0 0 0-4 0v8"/><path d="M18 8a2 2 0 1 1 4 0v6a8 8 0 0 1-8 8h-2c-2.8 0-4.5-.86-5.99-2.34l-3.6-3.6a2 2 0 0 1 2.83-2.82L7 15"/></svg>`),
		chevronD:  mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="6 9 12 15 18 9"/></svg>`),
		chevronL:  mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="15 18 9 12 15 6"/></svg>`),
		chevronR:  mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="9 18 15 12 9 6"/></svg>`),
		file:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="8" y1="13" x2="16" y2="13"/><line x1="8" y1="17" x2="13" y2="17"/></svg>`),
		fileCode:  mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><polyline points="10 13 8 15 10 17"/><polyline points="14 13 16 15 14 17"/></svg>`),
		goal:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9"><circle cx="12" cy="12" r="10"/><circle cx="12" cy="12" r="6"/><circle cx="12" cy="12" r="2" fill="currentColor"/></svg>`),
		paperclip: mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48"/></svg>`),
		edit:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.121 2.121 0 1 1 3 3L7 19l-4 1 1-4Z"/></svg>`),
		send:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round"><line x1="12" y1="19" x2="12" y2="5"/><polyline points="5 12 12 5 19 12"/></svg>`),
		closeX:    mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>`),
		sun:       mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/></svg>`),
		moon:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg>`),
		// Claude and Gemini color marks from LobeHub Icons.
		claude: mustSVG(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path d="M4.709 15.955l4.72-2.647.08-.23-.08-.128H9.2l-.79-.048-2.698-.073-2.339-.097-2.266-.122-.571-.121L0 11.784l.055-.352.48-.321.686.06 1.52.103 2.278.158 1.652.097 2.449.255h.389l.055-.157-.134-.098-.103-.097-2.358-1.596-2.552-1.688-1.336-.972-.724-.491-.364-.462-.158-1.008.656-.722.881.06.225.061.893.686 1.908 1.476 2.491 1.833.365.304.145-.103.019-.073-.164-.274-1.355-2.446-1.446-2.49-.644-1.032-.17-.619a2.97 2.97 0 01-.104-.729L6.283.134 6.696 0l.996.134.42.364.62 1.414 1.002 2.229 1.555 3.03.456.898.243.832.091.255h.158V9.01l.128-1.706.237-2.095.23-2.695.08-.76.376-.91.747-.492.584.28.48.685-.067.444-.286 1.851-.559 2.903-.364 1.942h.212l.243-.242.985-1.306 1.652-2.064.73-.82.85-.904.547-.431h1.033l.76 1.129-.34 1.166-1.064 1.347-.881 1.142-1.264 1.7-.79 1.36.073.11.188-.02 2.856-.606 1.543-.28 1.841-.315.833.388.091.395-.328.807-1.969.486-2.309.462-3.439.813-.042.03.049.061 1.549.146.662.036h1.622l3.02.225.79.522.474.638-.079.485-1.215.62-1.64-.389-3.829-.91-1.312-.329h-.182v.11l1.093 1.068 2.006 1.81 2.509 2.33.127.578-.322.455-.34-.049-2.205-1.657-.851-.747-1.926-1.62h-.128v.17l.444.649 2.345 3.521.122 1.08-.17.353-.608.213-.668-.122-1.374-1.925-1.415-2.167-1.143-1.943-.14.08-.674 7.254-.316.37-.729.28-.607-.461-.322-.747.322-1.476.389-1.924.315-1.53.286-1.9.17-.632-.012-.042-.14.018-1.434 1.967-2.18 2.945-1.726 1.845-.414.164-.717-.37.067-.662.401-.589 2.388-3.036 1.44-1.882.93-1.086-.006-.158h-.055L4.132 18.56l-1.13.146-.487-.456.061-.746.231-.243 1.908-1.312-.006.006z" fill="#D97757" fill-rule="nonzero"/></svg>`),
		gemini: mustSVG(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path d="M20.616 10.835a14.147 14.147 0 01-4.45-3.001 14.111 14.111 0 01-3.678-6.452.503.503 0 00-.975 0 14.134 14.134 0 01-3.679 6.452 14.155 14.155 0 01-4.45 3.001c-.65.28-1.318.505-2.002.678a.502.502 0 000 .975c.684.172 1.35.397 2.002.677a14.147 14.147 0 014.45 3.001 14.112 14.112 0 013.679 6.453.502.502 0 00.975 0c.172-.685.397-1.351.677-2.003a14.145 14.145 0 013.001-4.45 14.113 14.113 0 016.453-3.678.503.503 0 000-.975 13.245 13.245 0 01-2.003-.678z" fill="#3186FF"/><path d="M20.616 10.835a14.147 14.147 0 01-4.45-3.001 14.111 14.111 0 01-3.678-6.452.503.503 0 00-.975 0 14.134 14.134 0 01-3.679 6.452 14.155 14.155 0 01-4.45 3.001c-.65.28-1.318.505-2.002.678a.502.502 0 000 .975c.684.172 1.35.397 2.002.677a14.147 14.147 0 014.45 3.001 14.112 14.112 0 013.679 6.453.502.502 0 00.975 0c.172-.685.397-1.351.677-2.003a14.145 14.145 0 013.001-4.45 14.113 14.113 0 016.453-3.678.503.503 0 000-.975 13.245 13.245 0 01-2.003-.678z" fill="url(#gem-g0)"/><path d="M20.616 10.835a14.147 14.147 0 01-4.45-3.001 14.111 14.111 0 01-3.678-6.452.503.503 0 00-.975 0 14.134 14.134 0 01-3.679 6.452 14.155 14.155 0 01-4.45 3.001c-.65.28-1.318.505-2.002.678a.502.502 0 000 .975c.684.172 1.35.397 2.002.677a14.147 14.147 0 014.45 3.001 14.112 14.112 0 013.679 6.453.502.502 0 00.975 0c.172-.685.397-1.351.677-2.003a14.145 14.145 0 013.001-4.45 14.113 14.113 0 016.453-3.678.503.503 0 000-.975 13.245 13.245 0 01-2.003-.678z" fill="url(#gem-g1)"/><path d="M20.616 10.835a14.147 14.147 0 01-4.45-3.001 14.111 14.111 0 01-3.678-6.452.503.503 0 00-.975 0 14.134 14.134 0 01-3.679 6.452 14.155 14.155 0 01-4.45 3.001c-.65.28-1.318.505-2.002.678a.502.502 0 000 .975c.684.172 1.35.397 2.002.677a14.147 14.147 0 014.45 3.001 14.112 14.112 0 013.679 6.453.502.502 0 00.975 0c.172-.685.397-1.351.677-2.003a14.145 14.145 0 013.001-4.45 14.113 14.113 0 016.453-3.678.503.503 0 000-.975 13.245 13.245 0 01-2.003-.678z" fill="url(#gem-g2)"/><defs><linearGradient gradientUnits="userSpaceOnUse" id="gem-g0" x1="7" x2="11" y1="15.5" y2="12"><stop stop-color="#08B962"/><stop offset="1" stop-color="#08B962" stop-opacity="0"/></linearGradient><linearGradient gradientUnits="userSpaceOnUse" id="gem-g1" x1="8" x2="11.5" y1="5.5" y2="11"><stop stop-color="#F94543"/><stop offset="1" stop-color="#F94543" stop-opacity="0"/></linearGradient><linearGradient gradientUnits="userSpaceOnUse" id="gem-g2" x1="3.5" x2="17.5" y1="13.5" y2="12"><stop stop-color="#FABC12"/><stop offset=".46" stop-color="#FABC12" stop-opacity="0"/></linearGradient></defs></svg>`),
		// Uses the official LobeHub Antigravity arch silhouette with pure SVG radial
		// gradients instead of feGaussianBlur filters (which MyGo's SVG renderer omits).
		antigravity:  mustSVG(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z" fill="#3186FF"/><path d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z" fill="url(#agy-g0)"/><path d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z" fill="url(#agy-g1)"/><path d="M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z" fill="url(#agy-g2)"/><defs><radialGradient gradientUnits="userSpaceOnUse" id="agy-g0" cx="15.8" cy="4.2" r="9.5"><stop stop-color="#FC413D"/><stop offset="1" stop-color="#FC413D" stop-opacity="0"/></radialGradient><radialGradient gradientUnits="userSpaceOnUse" id="agy-g1" cx="9.2" cy="3.6" r="8.2"><stop stop-color="#FBBC04"/><stop offset="1" stop-color="#FBBC04" stop-opacity="0"/></radialGradient><radialGradient gradientUnits="userSpaceOnUse" id="agy-g2" cx="4.8" cy="11.4" r="9.2"><stop stop-color="#00B95C"/><stop offset="1" stop-color="#00B95C" stop-opacity="0"/></radialGradient></defs></svg>`),
		external:     mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/><polyline points="15 3 21 3 21 9"/><line x1="10" y1="14" x2="21" y2="3"/></svg>`),
		split:        mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2.5"/><line x1="12" y1="4" x2="12" y2="20"/></svg>`),
		chatIcon:     mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>`),
		pin:          mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/></svg>`),
		copyIcon:     mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>`),
		closeOthers:  mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="8" y="8" width="13" height="13" rx="2.5"/><path d="M5 16H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v1"/><path d="m12 12 5 5M17 12l-5 5"/></svg>`),
		arrowRight:   mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><line x1="5" y1="12" x2="19" y2="12"/><polyline points="13 6 19 12 13 18"/></svg>`),
		arrowLeft:    mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><line x1="19" y1="12" x2="5" y2="12"/><polyline points="11 6 5 12 11 18"/></svg>`),
		arrowDown:    mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><line x1="12" y1="5" x2="12" y2="19"/><polyline points="6 13 12 19 18 13"/></svg>`),
		arrowUp:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><line x1="12" y1="19" x2="12" y2="5"/><polyline points="6 11 12 5 18 11"/></svg>`),
		noColor:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="12" cy="12" r="9"/><line x1="5.6" y1="5.6" x2="18.4" y2="18.4"/></svg>`),
		settings:     mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.01a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.01a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>`),
		sliders:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><line x1="4" y1="21" x2="4" y2="14"/><line x1="4" y1="10" x2="4" y2="3"/><line x1="12" y1="21" x2="12" y2="12"/><line x1="12" y1="8" x2="12" y2="3"/><line x1="20" y1="21" x2="20" y2="16"/><line x1="20" y1="12" x2="20" y2="3"/><line x1="1" y1="14" x2="7" y2="14"/><line x1="9" y1="8" x2="15" y2="8"/><line x1="17" y1="16" x2="23" y2="16"/></svg>`),
		paletteIcon:  mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="13.5" cy="6.5" r=".8" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".8" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".8" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".8" fill="currentColor"/><path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.926 0 1.648-.746 1.648-1.688 0-.437-.18-.835-.437-1.125-.29-.289-.438-.652-.438-1.125a1.64 1.64 0 0 1 1.668-1.668h1.996c3.051 0 5.555-2.503 5.555-5.554C21.965 6.012 17.461 2 12 2z"/></svg>`),
		bell:         mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M18 8A6 6 0 0 0 6 8c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.73 21a2 2 0 0 1-3.46 0"/></svg>`),
		refresh:      mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><polyline points="23 4 23 10 17 10"/><path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10"/></svg>`),
		gauge:        mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M5 18a9 9 0 1 1 14 0H5z"/><path d="m12 14 4-4"/></svg>`),
		shield:       mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/></svg>`),
		info:         mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9.5"/><line x1="12" y1="16" x2="12" y2="11.5"/><circle cx="12" cy="8" r=".7" fill="currentColor"/></svg>`),
		stopSquare:   mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="6" width="12" height="12" rx="2.5"/></svg>`),
		trash:        mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/><path d="M10 11v6M14 11v6"/><path d="M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2"/></svg>`),
		panelLeft:    mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2.5"/><line x1="9" y1="4" x2="9" y2="20"/></svg>`),
		wrench:       mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"/></svg>`),
		brain:        mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M12 5a3 3 0 1 0-5.997.125 4 4 0 0 0-2.526 5.77 4 4 0 0 0 .556 6.588A4 4 0 1 0 12 18Z"/><path d="M12 5a3 3 0 1 1 5.997.125 4 4 0 0 1 2.526 5.77 4 4 0 0 1-.556 6.588A4 4 0 1 1 12 18Z"/><path d="M15 13a4.5 4.5 0 0 1-3-4 4.5 4.5 0 0 1-3 4"/><path d="M12 18v-5"/></svg>`),
		listChecks:   mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="m3 7 2 2 4-4"/><path d="m3 17 2 2 4-4"/><path d="M13 6h8"/><path d="M13 12h8"/><path d="M13 18h8"/></svg>`),
		pullRequest:  mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M13 6h3a2 2 0 0 1 2 2v7"/><line x1="6" y1="9" x2="6" y2="21"/></svg>`),
		github:       mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor" xmlns="http://www.w3.org/2000/svg"><path d="M12 .297c-6.63 0-12 5.373-12 12 0 5.303 3.438 9.8 8.205 11.385.6.113.82-.258.82-.577 0-.285-.01-1.04-.015-2.04-3.338.724-4.042-1.61-4.042-1.61C4.422 18.07 3.633 17.7 3.633 17.7c-1.087-.744.084-.729.084-.729 1.205.084 1.838 1.236 1.838 1.236 1.07 1.835 2.809 1.305 3.495.998.108-.776.417-1.305.76-1.605-2.665-.3-5.466-1.332-5.466-5.93 0-1.31.465-2.38 1.235-3.22-.135-.303-.54-1.523.105-3.176 0 0 1.005-.322 3.3 1.23.96-.267 1.98-.399 3-.405 1.02.006 2.04.138 3 .405 2.28-1.552 3.285-1.23 3.285-1.23.645 1.653.24 2.873.12 3.176.765.84 1.23 1.91 1.23 3.22 0 4.61-2.805 5.625-5.475 5.92.42.36.81 1.096.81 2.22 0 1.606-.015 2.896-.015 3.286 0 .315.21.69.825.57C20.565 22.092 24 17.592 24 12.297c0-6.627-5.373-12-12-12"/></svg>`),
		gitlab:       mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor" xmlns="http://www.w3.org/2000/svg"><path d="M23.955 13.587l-1.342-4.135-2.664-8.189a.455.455 0 0 0-.867 0L16.418 9.45H7.582L4.918 1.263a.455.455 0 0 0-.867 0L1.386 9.45.044 13.587a.924.924 0 0 0 .331 1.023L12 23.054l11.625-8.443a.92.92 0 0 0 .33-1.024"/></svg>`),
		alertCircle:  mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9.5"/><line x1="12" y1="8" x2="12" y2="12.5"/><circle cx="12" cy="16" r=".7" fill="currentColor"/></svg>`),
		sparkles:     mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="m12 3-1.9 5.8a2 2 0 0 1-1.3 1.3L3 12l5.8 1.9a2 2 0 0 1 1.3 1.3L12 21l1.9-5.8a2 2 0 0 1 1.3-1.3L21 12l-5.8-1.9a2 2 0 0 1-1.3-1.3Z"/></svg>`),
		eyeOff:       mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M9.88 9.88a3 3 0 1 0 4.24 4.24"/><path d="M10.73 5.08A10.43 10.43 0 0 1 12 5c7 0 10 7 10 7a13.16 13.16 0 0 1-1.67 2.68"/><path d="M6.61 6.61A13.526 13.526 0 0 0 2 12s3 7 10 7a9.74 9.74 0 0 0 5.39-1.61"/><line x1="2" y1="2" x2="22" y2="22"/></svg>`),
		gripVertical: mustSVG(`<svg viewBox="0 0 24 24" fill="currentColor"><circle cx="9" cy="6" r="1.5"/><circle cx="9" cy="12" r="1.5"/><circle cx="9" cy="18" r="1.5"/><circle cx="15" cy="6" r="1.5"/><circle cx="15" cy="12" r="1.5"/><circle cx="15" cy="18" r="1.5"/></svg>`),
		globe:        mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9.5"/><line x1="2.5" y1="12" x2="21.5" y2="12"/><path d="M12 2.5a14.5 14.5 0 0 1 0 19 14.5 14.5 0 0 1 0-19"/></svg>`),
		qrCode:       mustSVG(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><path d="M14 14h3v3h-3z"/><path d="M21 14h-1"/><path d="M21 21h-4v-1"/><path d="M14 21v-1"/></svg>`),
	}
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

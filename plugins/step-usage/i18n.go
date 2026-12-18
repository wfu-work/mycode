package main

import "github.com/wfu/mycode/sdk/plugin-go/sdui"

// The standalone plugin cannot import the desktop's internal i18n package.
// TestTimingLegendParity checks this wire copy against the bundled catalogs.
var timingLegend = sdui.LocalizedText{
	"zh-Hans": "缺少实测数据时，显示整步均速或首次活动耗时。汇总均值仅计入实测数据。",
	"zh-Hant": "缺少實測資料時，顯示整步均速或首次活動耗時。彙總平均值僅計入實測資料。",
	"en":      "Missing measurements use whole-step speed or time to first activity. Averages include only measured values.",
	"de":      "Fehlen Messwerte, erscheinen das Schritttempo oder die Zeit bis zur ersten Aktivität. Mittelwerte nutzen nur Messwerte.",
	"fr":      "À défaut de mesure, le débit de l’étape ou le délai avant la première activité s’affiche. Seules les mesures entrent dans les moyennes.",
	"es":      "Si faltan mediciones, se muestra la velocidad del paso o el tiempo hasta la primera actividad. Los promedios solo usan mediciones.",
	"ja":      "実測値がない場合はステップ全体の平均速度または最初の動作までの時間を表示します。平均には実測値のみを使います。",
	"ko":      "실측값이 없으면 단계 전체의 평균 속도나 첫 활동까지 걸린 시간을 표시합니다. 평균에는 실측값만 반영합니다.",
}

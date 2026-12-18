package main

import "github.com/wfu/mycode/sdk/plugin-go/sdui"

// The standalone plugin cannot import the desktop's internal i18n package.
// TestTimingLegendParity checks this wire copy against the bundled catalogs.
var timingLegend = sdui.LocalizedText{
	"zh-Hans": "≈ 表示整步均速或首次活动耗时。汇总均值仅计入实测数据。",
	"zh-Hant": "≈ 表示整步均速或首次活動耗時。彙總平均值僅計入實測資料。",
	"en":      "≈ marks whole-step speed or time to first activity. Averages use measured values only.",
	"de":      "≈ zeigt das Schritttempo oder die Zeit bis zur ersten Aktivität. Mittelwerte nutzen nur Messwerte.",
	"fr":      "≈ indique le débit par étape ou le délai avant la première activité. Seules les mesures entrent dans les moyennes.",
	"es":      "≈ indica la velocidad del paso o el tiempo hasta la primera actividad. Los promedios solo usan mediciones.",
	"ja":      "≈ はステップ全体の速度または最初の動作までの時間です。平均には実測値のみを使います。",
	"ko":      "≈는 단계 전체 속도 또는 첫 활동까지 걸린 시간입니다. 평균에는 실측값만 반영합니다.",
}

package components

import (
	_ "embed"

	"github.com/egoist/mygo/ui"
)

// Embedded official Inter v4 (SIL Open Font License 1.1) static TTF faces
// matching uiarc.dev's --font-body stack. Registering discrete weights ensures
// macOS CoreText resolves Light/Regular/Medium/SemiBold accurately instead of
// synthesizing faux weights from a single face.
var (
	//go:embed fonts/Inter-Light.ttf
	interLightTTF []byte
	//go:embed fonts/Inter-Regular.ttf
	interRegularTTF []byte
	//go:embed fonts/Inter-Medium.ttf
	interMediumTTF []byte
	//go:embed fonts/Inter-SemiBold.ttf
	interSemiBoldTTF []byte
)

func init() {
	for _, data := range [][]byte{
		interLightTTF,
		interRegularTTF,
		interMediumTTF,
		interSemiBoldTTF,
	} {
		_ = ui.RegisterFont(data, "Inter")
	}
}

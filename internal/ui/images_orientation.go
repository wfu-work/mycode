package mycodeui

import (
	"bytes"
	"encoding/binary"
	"image"
)

// MyGo applies JPEG orientation for display but does not expose the bitmap
// pixels. Mirror that transform when decoding a photo for editing or copying
// so the pointer still hits the pixel the user sees.
func photoOrientation(data []byte) uint16 {
	if !bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		return 1
	}
	for data = data[2:]; len(data) >= 4 && data[0] == 0xff && data[1] != 0xda; {
		end := int(binary.BigEndian.Uint16(data[2:])) + 2
		if end < 4 || end > len(data) {
			break
		}
		if data[1] != 0xe1 || !bytes.HasPrefix(data[4:end], []byte("Exif\x00\x00")) {
			data = data[end:]
			continue
		}
		tiff := data[10:end]
		if len(tiff) < 8 {
			break
		}
		var order binary.ByteOrder
		switch string(tiff[:4]) {
		case "II*\x00":
			order = binary.LittleEndian
		case "MM\x00*":
			order = binary.BigEndian
		default:
			return 1
		}
		offset := order.Uint32(tiff[4:])
		if offset < 8 || offset > uint32(len(tiff)-2) {
			break
		}
		count, entries := order.Uint16(tiff[offset:]), tiff[offset+2:]
		for count > 0 && len(entries) >= 12 {
			if order.Uint16(entries) == 0x112 && order.Uint16(entries[2:]) == 3 && order.Uint32(entries[4:]) == 1 {
				return order.Uint16(entries[8:])
			}
			count--
			entries = entries[12:]
		}
		break
	}
	return 1
}

func orientPhoto(src image.Image, orientation uint16) *image.NRGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if orientation >= 5 {
		w, h = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			sx, sy := x, y
			switch orientation {
			case 2, 3, 6, 7:
				sx = w - 1 - x
			}
			switch orientation {
			case 3, 4, 7, 8:
				sy = h - 1 - y
			}
			if orientation >= 5 {
				sx, sy = sy, sx
			}
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}

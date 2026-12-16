package mycodeui

import "testing"

func TestMessageGalleryLayout(t *testing.T) {
	single := messageGalleryLayout(1)
	if single.cardW != 320 || single.stageH != 220 || !single.showDims || single.collapseAt != 0 {
		t.Fatalf("unexpected single-image spec: %+v", single)
	}

	pair := messageGalleryLayout(2)
	triple := messageGalleryLayout(3)
	if pair != triple {
		t.Fatalf("expected 2 and 3 images to share side-by-side spec: %+v vs %+v", pair, triple)
	}
	if pair.cardW != 196 || pair.stageH != 140 || pair.showDims || pair.collapseAt != 0 {
		t.Fatalf("unexpected 2-3 image spec: %+v", pair)
	}

	grid := messageGalleryLayout(4)
	if grid.cardW != 172 || grid.stageH != 126 || grid.showDims || grid.collapseAt != 8 {
		t.Fatalf("unexpected 4+ image spec: %+v", grid)
	}

	// Square 1024x1024 inside 4+ grid fits cleanly without exceeding stage bounds.
	w, h := fitImageSize(1024, 1024, grid.cardW-grid.pad*2, grid.stageH-grid.pad*2)
	if w > grid.cardW-grid.pad*2 || h > grid.stageH-grid.pad*2 || w != h {
		t.Fatalf("expected square fit <= (%v,%v), got (%v,%v)", grid.cardW-grid.pad*2, grid.stageH-grid.pad*2, w, h)
	}
}

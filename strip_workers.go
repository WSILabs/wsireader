package wsireader

import "image"

// decodeWorker pulls tileKey requests from tileReqs, decodes via
// imageDecodedTile(WithScale), and stores into the cache.
//
// Exits when cancelCtx fires (Close cancels it). tileReqs is never
// closed, so workers idle on the channel between work and shutdown
// rather than exiting on a close signal — this keeps the channel
// sender-safe (no send-on-closed-channel race with Next/lookahead).
func (it *StripIterator) decodeWorker() {
	defer it.workersDone.Done()
	for {
		select {
		case k := <-it.tileReqs:
			it.decodeAndStore(k)
		case <-it.cancelCtx.Done():
			return
		}
	}
}

// decodeAndStore decodes one tile and stores it in the cache (with
// any error). The caller (lookahead) has already reserve()'d the
// key, so this is unconditional put.
func (it *StripIterator) decodeAndStore(k tileKey) {
	opts := []DecodeOption{WithFormat(it.format)}
	if it.idctScale > 1 {
		opts = append(opts, WithScale(it.idctScale))
	}
	img, err := it.slide.imageDecodedTile(it.imageIdx, it.sourceLevel.Index, k.tx, k.ty, opts...)
	it.cache.put(k, img, err)
}

// lookahead walks output strips in order, enqueueing tile decode
// requests for strips within [currentStrip, currentStrip + lookahead].
// Exits when cancelCtx fires or all strips' tiles have been enqueued.
func (it *StripIterator) lookahead() {
	defer it.lookaheadDone.Done()

	dispatchedStrip := 0 // last strip whose tiles we've enqueued

	for {
		// Compute the cap of strips we should have enqueued for, given
		// the current consumer position.
		it.mu.Lock()
		consumerStrip := it.nextStrip
		closed := it.closed
		it.mu.Unlock()
		if closed {
			return
		}
		targetCap := consumerStrip + it.cfg.lookahead

		// Enqueue tiles for strips up through targetCap (inclusive).
		for dispatchedStrip <= targetCap && dispatchedStrip < it.stripsTotal {
			tiles := it.tilesForStrip(dispatchedStrip)
			for _, k := range tiles {
				if !it.cache.reserve(k) {
					if it.cancelCtx.Err() != nil {
						return // shut down: reserve refuses every key
					}
					continue // already requested or cached
				}
				select {
				case it.tileReqs <- k:
				case <-it.cancelCtx.Done():
					return
				}
			}
			dispatchedStrip++
		}

		if dispatchedStrip >= it.stripsTotal {
			return // all done
		}

		// Wait for consumer to advance.
		select {
		case <-it.advance:
		case <-it.cancelCtx.Done():
			return
		}
	}
}

// tilesForStrip computes the set of source-level tile keys that
// overlap the given output strip's source-level coverage.
func (it *StripIterator) tilesForStrip(stripIdx int) []tileKey {
	// Output strip rows: [stripIdx*stripHeight, min((stripIdx+1)*stripHeight, outSize.Y))
	outY0 := stripIdx * it.stripHeight
	outY1 := outY0 + it.stripHeight
	if outY1 > it.outSize.Y {
		outY1 = it.outSize.Y
	}

	// The effective-level pixels the strip reads, as Next gathers them
	// (stripWindow, #211), clipped to the level.
	win, _ := it.stripWindow(outY0, outY1)
	clip := win.Intersect(image.Rect(0, 0, it.effLevelW, it.effLevelH))
	if clip.Empty() {
		return nil
	}
	levelX0, levelY0, levelX1, levelY1 := clip.Min.X, clip.Min.Y, clip.Max.X, clip.Max.Y

	// Layout-aware tile selection (opentile-go#60): for readers with a non-regular tile
	// grid (e.g. BIF with overlapping tiles), use TilesIntersecting to get the
	// correct set. The effective-domain coords must be scaled back up to level
	// coords (multiply by idctScale) for the regionLayout query.
	if rl := it.layout; rl != nil {
		es := it.idctScale
		if es < 1 {
			es = 1
		}
		lvlX0, lvlY0 := levelX0*es, levelY0*es
		lvlW, lvlH := (levelX1-levelX0)*es, (levelY1-levelY0)*es
		if lvlW <= 0 || lvlH <= 0 {
			return nil
		}
		tps := rl.TilesIntersecting(it.sourceLevel.Index, lvlX0, lvlY0, lvlW, lvlH)
		sub, isSub := rl.(subtileLayout)
		keys := make([]tileKey, 0, len(tps))
		seen := make(map[tileKey]struct{}, len(tps))
		for _, tp := range tps {
			col, row := tp.Col, tp.Row
			if isSub {
				// Subtile units (BIF reduced levels) share a stored source tile;
				// decode the SOURCE, deduplicated, not the per-frame unit index.
				col, row, _, _ = sub.SubtileSource(it.sourceLevel.Index, tp.Col, tp.Row)
			}
			k := tileKey{tx: col, ty: row}
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
		return keys
	}

	tileW := it.effTileW
	tileH := it.effTileH
	if tileW <= 0 || tileH <= 0 {
		return nil
	}

	txMin := levelX0 / tileW
	tyMin := levelY0 / tileH
	txMax := (levelX1 - 1) / tileW
	tyMax := (levelY1 - 1) / tileH

	keys := make([]tileKey, 0, (txMax-txMin+1)*(tyMax-tyMin+1))
	for ty := tyMin; ty <= tyMax; ty++ {
		for tx := txMin; tx <= txMax; tx++ {
			keys = append(keys, tileKey{tx: tx, ty: ty})
		}
	}
	return keys
}

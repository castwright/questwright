//go:build browser

package server

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// writePack makes a sprite pack with one hero, the adventurer: magenta standing,
// cyan attacking, two frames of each.
func writePack(t *testing.T) string {
	t.Helper()
	sheet := image.NewNRGBA(image.Rect(0, 0, 40, 90))
	for y := range 90 {
		for x := range 40 {
			c := color.NRGBA{255, 0, 255, 255}
			if y >= 60 {
				c = color.NRGBA{0, 255, 255, 255}
			}
			sheet.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, sheet); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	const manifest = `{"format": 0, "name": "Test Heroes", "author": "<b>Ann</b>", "license": "CC0-1.0",
		"frame": {"width": 20, "height": 30}, "anchor": {"x": 10, "y": 29},
		"animations": {"idle": {"row": 0, "frames": 2, "fps": 2, "loop": true}, "walk": {"row": 1, "frames": 2, "fps": 2}, "attack": {"row": 2, "frames": 2, "fps": 9}},
		"avatars": [{"id": "adventurer", "name": "A", "sheet": "a.png", "scale": 2}]}`
	for name, data := range map[string][]byte{"pack.json": []byte(manifest), "a.png": b.Bytes()} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A world's sprite pack dresses the heroes it covers in fights and raids, and
// nobody else. A broken one changes nothing.
func TestBrowserSpritePack(t *testing.T) {
	pw := newPlayWorld(t, "Bob", func(c *Config) { c.Worlds[0].SpritePack = writePack(t) })
	broken := newPlayWorld(t, "Bob", func(c *Config) { c.Worlds[0].SpritePack = t.TempDir() })
	chrome := startChrome(t)
	b := openTab(chrome, t, pw)
	b.sees("credit", "Test Heroes by <b>Ann</b>, CC0-1.0")
	b.must(`(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites, loadPack } = await import('./static/sprites.js'), { Battle } = await import('./static/battle.js'), { Raid } = await import('./static/raid.js');
		const sprites = await loadSprites(), c = document.createElement('canvas'), out = [];
		sprites.pack = await loadPack();
		c.style.cssText = 'width:300px;height:400px';
		document.body.append(c);
		const v = new TopDown(c, sprites, { towns: [], size: 500 });
		v.stop();
		v.resize();
		// How tall the pack's hero stands, by color, in art pixels.
		const tall = (r, g, b) => {
			const { data, width } = v.g.getImageData(0, 0, v.w, v.h), rows = new Set();
			for (let i = 0; i < data.length; i += 4) if (data[i] === r && data[i + 1] === g && data[i + 2] === b) rows.add(Math.floor(i / 4 / width));
			return rows.size;
		};
		const look = (what) => { v.draw(); out.push(what + ' ' + tall(255, 0, 255) + ' ' + tall(0, 255, 255)); };
		const fight = { key: 'a', name: 'A', foe: 'a dire wolf', biome: 'plains', hp: 9, max_hp: 9, foe_hp: 9, result: 'won', rounds: [{ dealt: 9, taken: 0, hp: 9, foe_hp: 0 }] };
		v.show = new Battle(sprites, fight, { cls: '' }, false);
		look('waits');
		v.show.step(1.4);
		look('strikes');
		v.show = new Battle(sprites, fight, { cls: 'bard' }, false);
		look('bard');
		v.show = new Raid(sprites, { name: 'Gone', biome: 'plains', hp: 5, max_hp: 9 }, [{ cls: 'nobody' }], true);
		look('raid');
		c.remove();
		window.packed = out.join(', ');
	})().catch((e) => { window.packed = String(e.stack || e); }), ''`)
	b.until("the pack drawn", `!!window.packed`)
	if got, want := b.must(`window.packed`), "waits 60 0, strikes 0 60, bard 0 0, raid 60 0"; got != want {
		t.Errorf("drew %q; want %q", got, want)
	}

	b = openTab(chrome, t, broken)
	b.scenery()
	if s := b.must(visibleText("credit")); s != "" {
		t.Errorf("a broken pack is credited: %q", s)
	}
}

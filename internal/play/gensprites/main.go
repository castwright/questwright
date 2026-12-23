// Command gensprites draws the play client's placeholder art: one PNG sheet
// and the manifest that says where each sprite is. Real art (#20) replaces its
// output, not the client: anything that writes the same manifest will do.
//
//	go run ./gensprites static/sprites
package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"sort"
)

// inks are the colors the drawings below use, by letter.
var inks = map[rune]string{
	'o': "#1b1a22",                 // outline
	's': "#e3ae83", 'S': "#b97f5b", // skin
	'k': "#1b1a22",                 // eyes
	'w': "#eef0e6", 'W': "#b8bfc4", // white, steel
	'y': "#f2c14e", 'Y': "#b98525", // gold
	'n': "#8a5a34", 'N': "#5d3b23", // wood
	'g': "#6fae4d", 'G': "#3f7a3c", // leaf
	'r': "#c8483f", 'R': "#7f2b32", // red
	'b': "#5b86c9", 'B': "#36558c", // blue
	'p': "#8d62b8", 'P': "#573b7d", // purple
	'e': "#8e8f98", 'E': "#5f616c", // grey
	't': "#d8c18a", 'T': "#b39a62", // sand
	'm': "#5a6a48", 'M': "#3c4a36", // mud
	'a': "#7fc4d4", 'A': "#4a8fae", // water
	'i': "#f6f8fb", 'I': "#c4d6e4", // snow
}

// body is a hero facing right; c/C are cloth, h/H hair, l legs.
var body = []string{
	"................",
	"................",
	"................",
	"................",
	".....oooooo.....",
	"....ohhhhhho....",
	"....ohhhhhho....",
	"....ohhsssso....",
	"....ohssksko....",
	"....osssssso....",
	".....oSssso.....",
	"....occcccco....",
	"...ocCccccco....",
	"...osCcccCso....",
	"...osCCCCCso....",
	"....occcccco....",
}

var legs = [][]string{
	{"....ollollo.....", "....ollollo.....", "....onoono......", "....ooo.ooo....."},
	{"....olllllo.....", "...ollo.ollo....", "...ono...ono....", "...oo....oo....."},
	{"....ollollo.....", "....ollollo.....", ".....onono......", ".....ooooo......"},
	{"....olllllo.....", "....olollo......", "...ono.ono......", "...oo..ooo......"},
}

// class is what sets one hero apart: cloth and hair inks, and what's drawn on top.
type class struct {
	c, C, h, l string
	over       []string
}

var classes = map[string]class{
	"adventurer": {"#a98f63", "#7d6744", "#6b4427", "#5d5145", nil},
	"fighter": {"#9aa5b1", "#6c7784", "#7b8794", "#4b5563", []string{
		"", "", "", ".....rr.........", "....rrWWWWo.....", "....oWWWWWWo..o.", "....oWWWWWWo.oWo", ".............oWo", ".............oWo",
		".............oWo", ".............oWo", ".............oWo", "............oyyy", "............oso.", ".............n.."}},
	"ranger": {"#5f8f4a", "#3d6635", "#3d6635", "#6b5138", []string{
		"", "", "", "", ".....GGGGGG.....", "....GGGGGGGG..n.", "....GGG.......wn", "....GG........wn", "....GG.......w.n", "..............wn",
		".............w.n", ".............w.n", ".............w.n", "............osn.", "..............n."}},
	"rogue": {"#4a4658", "#312e3d", "#312e3d", "#2f2c39", []string{
		"", "", "", "", ".....RRRRRR.....", "....RRRRRRRR....", "....RRR.........", "....RR..........", "....RR..........", "....RRRRRRRR....",
		"", "", "..............W.", ".............W..", "............n..."}},
	"cleric": {"#ece6d2", "#c9bd98", "#d8b25a", "#c9bd98", []string{
		"", "", "", "", "", "", "", "", "", "............eWe.", "............WeW.", "............eWe.", ".......y.....n..", "......yyy....n..", ".......y.....n..", ".............n.."}},
	"bard": {"#c0527a", "#873757", "#a35a2b", "#4f3f73", []string{
		"", "..y.............", "...y............", "....pppppp......", "...pppppppp.....", "..PPPPPPPPPP....", "", "", "", "",
		"", "..............nn", "........nnn..nn.", ".......nnoYnnn..", ".......nnnYn....", "........nnn....."}},
	"wizard": {"#4d62b5", "#33427f", "#dcdfe4", "#33427f", []string{
		"........bb......", ".......bbb......", "......bbybb.....", ".....bbbbbb...a.", "....bbbybbbb.aaa", "..BBBBBBBBBBB.a.", "..............n.", "..............n.", "..............n.",
		".....wwww.....n.", "......www.....n.", "......ww......n.", "..............n.", "..............n.", "..............n.", "..............n.", "..............n."}},
}

// art is everything that isn't a hero: name to frames of rows.
var art = map[string][][]string{
	"pet/wolf": {
		{"................", "................", "...........o.o..", "..........oEoEo.", ".o........oeeeo.", "oeo......oeekeoo", "oeeoooooooeeeewo", ".oeeeeeeeeeewwo.", "..oeeeeeeeeeoo..", "..oeeEEEeeeeo...", "..oeo...oeoeo...", "..oo.....o.oo..."},
		{"................", "................", "...........o.o..", "..........oEoEo.", "..........oeeeo.", ".o.......oeekeoo", "oeooooooooeeeewo", "oeeeeeeeeeeewwo.", ".ooeeeeeeeeeoo..", "..oeeEEEeeeeo...", "...oeo..oeeo....", "...oo....oo....."},
	},
	"pet/dire boar": {
		{"................", "................", "................", "....ooooooo.....", "..ooNNNNNNNoo...", ".onnnnnnnnnnnoo.", "onnnnnnnnnnknnno", "onnnnnnnnnnnnnSo", ".onnnnnnnnnnwwo.", "..onNNnnnNNnoo..", "..ono.ono.ono...", "..oo..oo..oo...."},
		{"................", "................", "................", "................", "...oooooooo.....", ".oonNNNNNNNooo..", "onnnnnnnnnnknnno", "onnnnnnnnnnnnnSo", ".onnnnnnnnnnwwo.", "..onNNnnnNNnoo..", "...ono.ono.ono..", "...oo..oo..oo..."},
	},
	"pet/hawk": {
		{"......oo........", ".....onno.......", "....onnno..ooo..", "....onnnno.owko.", ".....onnnnowwyyo", "......onnnnwwo..", "..ooooonnnwwo...", ".oNNNnnnnwwo....", "..oooooowwo.....", "........oo......", "................", "................"},
		{"................", "................", "...........ooo..", "..........owko..", "....ooooooowwyyo", "..oonnnnnnnwwo..", ".oNNnnnnnnwwo...", "oNNooonnnwwo....", ".oo..onnnoo.....", "....onnno.......", "....onno........", ".....oo........."},
	},
	"pet/imp": {
		{"................", ".....o....o.....", ".....ro..or.....", "..o..orrrro..o..", ".oRo.orkrko.oRo.", ".oRRoorrrroooRo.", ".oRRRorwwroRRRo.", "..ooRorrrroRoo..", "....orrrrrro....", ".....orrrro..o..", ".....oro.oroor..", ".....oo...oooo.."},
		{".....o....o.....", ".....ro..or.....", ".....orrrro.....", ".....orkrko.....", "..oooorrrrooooo.", ".oRRRorwwroRRRo.", ".oRRoorrrrooRRo.", ".oRo.orrrro..oRo", "..o..orrrro...o.", ".....oro.oro.o..", ".....oo...ooor..", "............oo.."},
	},
	"pet/owlbear": {
		{"...oo.....oo....", "...ono...ono....", "...onnooonno....", "..onwwnnnwwno...", "..onwkwnwkwno...", "..onnwwywwnno...", "..onnnnyynnno...", ".onnNnnnnnNnno..", ".onnnNnnnNnnno..", ".onNnnnnnnnNno..", "..onnnooonnno...", "..oooo...oooo..."},
		{"................", "...oo.....oo....", "...onoooooono...", "..onwwnnnwwno...", "..onwkwnwkwno...", "..onnwwywwnno...", "..onnnnyynnno...", ".onnNnnnnnNnno..", ".onnnNnnnNnnno..", ".onNnnnnnnnNno..", "..onnnooonnno...", "..oooo...oooo..."},
	},
	"ground/plains":   {{"gggggggggggggggg", "gGgggggGggggggGg", "ggggGgggggGggggg", "GGGgGGGGgGGGgGGG", "nGnnnGnnGnnnnGnn", "nnnnnnnnnnnNnnnn", "nnNnnnnnnnnnnnnn", "nnnnnnnNnnnnnNnn"}},
	"ground/forest":   {{"GGGGGGGGGGGGGGGG", "GmGGGgGGGmGGGgGG", "GGGmGGGGGGGmGGGG", "mmGmmmGmmmGmmmGm", "NmNNNmNNmNNNNmNN", "NNNNNNNNNNNNNNNN", "NNoNNNNNNNNNoNNN", "NNNNNNoNNNNNNNNN"}},
	"ground/mountain": {{"iiiiiiiiiiiiiiii", "iIiiiiIiiiiiIiii", "eIIeiIeeIIieIIei", "eeeeeeeeeeeeeeee", "eEeeeeeEeeeeeEee", "eeeeEeeeeeEeeeee", "EeeeeeEeeeeeeeEe", "eeeeeeeeeEeeeeee"}},
	"ground/swamp":    {{"mmmmmmmmmmmmmmmm", "mMmmgmmmMmmmmgmm", "MmMMmMmMMmMMmMmM", "MMMMMMMMMMMMMMMM", "MMAAMMMMMMAAAMMM", "MAAAAMMMMAAAAAMM", "MMMMMMMMMMMMMMMM", "MMMoMMMMMoMMMMMM"}},
	"ground/coast":    {{"tttttttttttttttt", "tTtttttTtttttTtt", "ttttTttttttTtttt", "tttttttttttttttt", "TttTTttTtttTTttT", "TTTTTTTTTTTTTTTT", "TTTtTTTTTTtTTTTT", "TTTTTTTTTTTTTTTT"}},
	"ground/dungeon":  {{"EEEEEEEEEEEEEEEE", "EeeeeeeEeeeeeeeE", "EeeeeeeEeeeeeeeE", "oooooooooooooooo", "eeeoEeeeeeeoEeee", "eeeoEeeeeeeoEeee", "oooooooooooooooo", "EEEEEEEoEEEEEEEo"}},
	"prop/grass":      {{"................", "................", "................", "...g............", "...g..g.....g...", ".g.g.g...g..g.g.", ".gGgGg...gG.gGg.", "..GGG.....GGGG.."}},
	"prop/flower":     {{"................", "................", "..r.............", ".ryr......y.....", "..r......ywy....", "..G..g....y.....", ".gG.gG....G..g..", "..GGG....GGGG..."}},
	"prop/rock":       {{"................", "......iiii......", "....iiiIIIe.....", "...eeIeeeeeE....", "..eeeeeeeEEEE...", ".eeeeEeeeeEEEE..", ".eeEEEeeeEEEEEE.", "EEEEEEEEEEEEEEEE"}},
	"prop/reeds":      {{"..n.......n.....", "..n...n...n..n..", "..n...n...n..n..", "..g...n...g..n..", ".gg.g.g..gg..g..", "..g.g.gg..g.gg..", "..gg..g...gg.g..", "..G...G...G..G.."}},
	"prop/shell":      {{"................", "................", "................", "................", "...w............", "..wrw.......yy..", ".wrwrw.....yYYy.", "..www.......yy.."}},
	"prop/torch":      {{".......y........", "......yry.......", "......yry.......", ".......n........", ".......n........", ".....NNnNN......", ".......n........", "................"}},
	"prop/tree": {{".......GG.......", ".....GGggGG.....", "....GggggggG....", "...GggGggggGG...", "..GggggggGgggG..", "..GgGgggggggGG..", ".GgggggGggggggG.", ".GGggGggggGggGG.",
		".GgGgggggggggGG.", "..GGgggGggGgGG..", "...GGGggggGGG...", ".....GGnNGG.....", ".......nN.......", ".......nN.......", ".......nN.......", "......nnNN......"}},
	"prop/pine": {{".......i........", "......iGi.......", "......GGG.......", ".....iGGGi......", "....GGGGGGG.....", "......GGG.......", "....iGGGGGi.....", "...GGGGGGGGG....",
		".....GGGGG......", "...iGGGGGGGi....", "..GGGGGGGGGGG...", ".GGGGGGGGGGGGG..", ".......N........", ".......N........", ".......N........", "......NNN......."}},
	"prop/palm": {{"...GG....GG.....", ".GGggG..GggGG...", "GggGGgGGgGGggG..", ".G...GggG...gG..", "...GGgnngGG..G..", "..GgG.nn.GgG....", "..G...nN...G....", "......nn........",
		".....nn.........", ".....nN.........", ".....nn.........", ".....nn.........", ".....nN.........", ".....nn.........", ".....nn.........", "....nnNn........"}},
	"prop/deadtree": {{"..N......N......", "..NN....NN..N...", "...N.N..N..NN...", "...NNN.NN..N....", ".....NNN..NN....", "......NN.NN.....", "......NNNN......", ".......NN.......",
		".......NN.......", ".......NN.......", ".......NM.......", ".......NN.......", ".......NN.......", "......MNN.......", "......NNN.......", ".....NNNNN......"}},
	"town": {{
		"................................",
		"......................y.........",
		".....................yr.........",
		".....................nrr........",
		".....................n..........",
		"....................rrr.........",
		"...................rrRrr........",
		"..................rrRrRrr.......",
		".................rRrrRrrRr......",
		".......rrrr.......ooooooo.......",
		"......rrRrrr......otttTto.......",
		".....rRrrrRrr.....ottyyto.......",
		"....rrrRrrrrRr....ottyyto.......",
		"...rrRrrrRrrrrr...otTtTto.......",
		"..rRrrrRrrrRrrRr..ottttto.......",
		"...oooooooooooo...otTttTo.......",
		"...otttttttttto..oottttto.......",
		"...ottyytttyyto.rrrRrrrrRrr.....",
		"...ottyyTttyyto.oooooooooo......",
		"...otttttttttto.owwwwwwwwo......",
		"...otTttoooottto.wwyywwyywo.....",
		"...ottttonNotTto.wwyywwyywo.....",
		"...ottttonNotttoowwwwwwwwwo.....",
		"...otttTonNottTtoowwwonnowo.....",
		"...ottttonNotttttowwwonnowo.....",
		"...oooooooooooooooooooooooo.....",
	}},
	"boss": {
		{
			"................................",
			"......oo..................o.....",
			".....oRRo...............ooRo....",
			".....oRRRo.............oRRRo....",
			"......oRRRo...o..o....oRRRRo....",
			"......oRrRRo..yo.oy..oRRrRRo....",
			".......oRrRRo.orrro.oRRrRRo.....",
			".......oRRrRRorrrrrooRrRRRo.....",
			"........oRrRRrrrrrrrRRrRRo......",
			"........oRRrRryyryyrRrRRo.......",
			".........oRrRrykrkyrRrRRo.......",
			"..........oRrrrrrrrrrRRo........",
			"...........orrwrrwrrroo.........",
			"...........orrRRRRRrro..........",
			"............orwRRRwro...........",
			"...........oorrrrrrroo..........",
			"..........orrryyyyyrrro.........",
			".........orrryyYYYyyrrro........",
			".........orrryyyyyyyrrro.....o..",
			"........orrRryyYYYyyrRrro...oro.",
			"........orrRryyyyyyyrRrro...oro.",
			"........owwRrryYYYyrrRwwo..orro.",
			".........oo.orryyyrro.oo..orro..",
			"............orrrrrrrroooorrro...",
			"...........orrRo.oRrrrrrrrro....",
			"...........orrro.orrroooooo.....",
			"..........owrwro.orwrwo.........",
			"..........oooooo.oooooo.........",
		},
	},
	"tombstone": {{"................", "................", ".....ooooo......", "....oeeeeeo.....", "...oeeEEEeeo....", "...oeeeEeeeo....", "...oeeeEeeeo....", "...oeeeeeeeo....", "...oeeeeeeeo....", "..gogeeegeego...", ".gGgGggGgGgGgg..", "................"}},
}

// biomes ties each terrain to its art and sky.
var biomes = map[string]map[string]any{
	"plains":   {"ground": "ground/plains", "props": []string{"prop/grass", "prop/flower", "prop/tree", "prop/grass"}, "sky": []string{"#6db3d6", "#d6ecd8"}, "ridge": "#7fae78"},
	"forest":   {"ground": "ground/forest", "props": []string{"prop/tree", "prop/tree", "prop/grass", "prop/tree"}, "sky": []string{"#4f8a94", "#b7d3a8"}, "ridge": "#3f6b4c"},
	"mountain": {"ground": "ground/mountain", "props": []string{"prop/rock", "prop/pine", "prop/rock"}, "sky": []string{"#7c9cc4", "#e6eef4"}, "ridge": "#8c9ab0"},
	"swamp":    {"ground": "ground/swamp", "props": []string{"prop/reeds", "prop/deadtree", "prop/reeds"}, "sky": []string{"#4b5a4c", "#a3a877"}, "ridge": "#47553f"},
	"coast":    {"ground": "ground/coast", "props": []string{"prop/palm", "prop/shell", "prop/shell"}, "sky": []string{"#58b4dc", "#f3e6c4"}, "ridge": "#3f86ad"},
	"dungeon":  {"ground": "ground/dungeon", "props": []string{"prop/torch"}, "sky": []string{"#15141c", "#2c2a38"}, "ridge": "#211f2b"},
}

type sprite struct {
	Image  string  `json:"image"`
	X      int     `json:"x"`
	Y      int     `json:"y"`
	W      int     `json:"w"`
	H      int     `json:"h"`
	Frames int     `json:"frames"` // laid out left to right
	FPS    float64 `json:"fps,omitempty"`
}

func ink(s string) color.NRGBA {
	var c color.NRGBA
	if _, err := fmt.Sscanf(s, "#%02x%02x%02x", &c.R, &c.G, &c.B); err != nil {
		log.Fatalf("bad color %q: %v", s, err)
	}
	c.A = 255
	return c
}

func draw(img *image.NRGBA, x0, y0, w int, rows []string, own map[rune]string) {
	for y, row := range rows {
		x := 0
		for _, r := range row {
			if x >= w {
				break
			}
			hex, ok := own[r]
			if !ok {
				hex, ok = inks[r]
			}
			if ok {
				img.SetNRGBA(x0+x, y0+y, ink(hex))
			}
			x++
		}
	}
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: gensprites <dir>")
	}
	const sheet, width = "placeholder.png", 128
	img := image.NewNRGBA(image.Rect(0, 0, width, 1024))
	sprites := map[string]sprite{}
	x, y, rowH := 0, 0, 0
	place := func(name string, w, h, frames int, fps float64) sprite {
		if x+w*frames > width {
			x, y, rowH = 0, y+rowH, 0
		}
		s := sprite{Image: sheet, X: x, Y: y, W: w, H: h, Frames: frames, FPS: fps}
		sprites[name] = s
		x, rowH = x+w*frames, max(rowH, h)
		return s
	}

	for _, name := range keys(classes) {
		c := classes[name]
		own := map[rune]string{'c': c.c, 'C': c.C, 'h': c.h, 'l': c.l}
		s := place("hero/"+name, 16, 20, len(legs), 6)
		for f, l := range legs {
			fx := s.X + f*s.W
			draw(img, fx, s.Y, s.W, body, own)
			draw(img, fx, s.Y+len(body), s.W, l, own)
			draw(img, fx, s.Y, s.W, c.over, nil)
		}
	}
	for _, name := range keys(art) {
		frames := art[name]
		s := place(name, len([]rune(frames[0][0])), len(frames[0]), len(frames), 0)
		if len(frames) > 1 {
			s.FPS = 5
			sprites[name] = s
		}
		for f, rows := range frames {
			draw(img, s.X+f*s.W, s.Y, s.W, rows, nil)
		}
	}

	dir := os.Args[1]
	out, err := os.Create(filepath.Join(dir, sheet))
	if err != nil {
		log.Fatal(err)
	}
	if err := png.Encode(out, img.SubImage(image.Rect(0, 0, width, y+rowH))); err != nil {
		log.Fatal(err)
	}
	if err := out.Close(); err != nil {
		log.Fatal(err)
	}
	blob, err := json.MarshalIndent(map[string]any{"sprites": sprites, "biomes": biomes}, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(blob, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

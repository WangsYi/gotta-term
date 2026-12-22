package theme

import (
	"bytes"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

// All built-in ANSI palettes, named after the
// community themes they follow (Solarized, Gruvbox, Dracula).
var (
	darkNormal    = ansi("#38322E", "#F26344", "#38C172", "#FFCC00", "#6B92FF", "#D494E8", "#7EC4B6", "#DFDAD3")
	darkBright    = ansi("#988F86", "#FF866A", "#63D693", "#FFDA47", "#94B2FF", "#E6B8F5", "#A5DAD0", "#FAF8F5")
	lightNormal   = ansi("#14110F", "#C43215", "#157A47", "#8A6700", "#254EDB", "#7A3E9D", "#1D6F66", "#DFDAD3")
	lightBright   = ansi("#6C6660", "#E03F1F", "#1F9E5E", "#B38600", "#335DDB", "#9352B8", "#2B8A80", "#FAF8F5")
	solDarkNormal = ansi("#073642", "#DC322F", "#859900", "#B58900", "#268BD2", "#D33682", "#2AA198", "#EEE8D5")
	solDarkBright = ansi("#002B36", "#CB4B16", "#586E75", "#657B83", "#839496", "#6C71C4", "#93A1A1", "#FDF6E3")
	solLtNormal   = ansi("#073642", "#DC322F", "#859900", "#B58900", "#268BD2", "#D33682", "#2AA198", "#EEE8D5")
	solLtBright   = ansi("#002B36", "#CB4B16", "#586E75", "#657B83", "#839496", "#6C71C4", "#93A1A1", "#FDF6E3")
	draculaNormal = ansi("#000000", "#FF5555", "#50FA7B", "#F1FA8C", "#BD93F9", "#FF79C6", "#8BE9FD", "#BBBBBB")
	draculaBright = ansi("#555555", "#FF5555", "#50FA7B", "#F1FA8C", "#CAA9FA", "#FF79C6", "#8BE9FD", "#FFFFFF")
	phenNormal    = ansi("#121212", "#D22D1E", "#1CA05A", "#E5A01A", "#3780E9", "#BF409D", "#799C92", "#FAF9F6")
	phenBright    = ansi("#292929", "#AE756F", "#789B88", "#BD9F65", "#6F839F", "#A57899", "#BFC5C3", "#FFFFFF")
	gruvDkNormal  = ansi("#282828", "#CC241D", "#98971A", "#D79921", "#458588", "#B16286", "#689D6A", "#A89984")
	gruvDkBright  = ansi("#928374", "#FB4934", "#B8BB26", "#FABD2F", "#83A598", "#D3869B", "#8EC07C", "#EBDBB2")
	gruvLtNormal  = ansi("#FBF1C7", "#CC241D", "#98971A", "#D79921", "#458588", "#B16286", "#689D6A", "#7C6F64")
	gruvLtBright  = ansi("#928374", "#9D0006", "#79740E", "#B57614", "#076678", "#8F3F71", "#427B58", "#3C3836")
	flarNormal    = ansi("#2E333D", "#D66060", "#64AF86", "#CAA358", "#5C80B2", "#B766A1", "#8069A1", "#F0F4F7")
	flarBright    = ansi("#37404A", "#EB8282", "#64AF86", "#CAA358", "#5C80B2", "#B766A1", "#8069A1", "#FFFFFF")
	adebNormal    = ansi("#121212", "#C76156", "#57C78A", "#C8A35A", "#5785C7", "#C756A9", "#57C7C3", "#EEEDEB")
	adebBright    = ansi("#292929", "#D22D1E", "#1CA05A", "#E5A01A", "#1458B8", "#A43787", "#4D9989", "#FFFFFF")
)

// Builtins is every bundled theme, in picker order.
var Builtins = []*ThemeDef{
	// Default Dark & Light themes follow AstraFoundry Sunbeam (warm ink + signature yellow).
	{Name: "Dark", DarkDetails: true, Background: solid(ui.Hex("#110F0D")), Foreground: ui.Hex("#FAF8F5"), Accent: solid(ui.Hex("#FFCC00")), Normal: darkNormal, Bright: darkBright},
	{Name: "Light", Background: solid(ui.Hex("#FAF8F5")), Foreground: ui.Hex("#14110F"), Accent: solid(ui.Hex("#8A6700")), Normal: lightNormal, Bright: lightBright},
	{Name: "Tern", DarkDetails: true, Background: solid(ui.Hex("#141518")), Foreground: ui.Hex("#EDEDED"), Accent: solid(ui.Hex("#44CFFF")), Normal: ansi("#4F4F56", "#FF6B6B", "#4ADE80", "#FACC15", "#60A5FA", "#A86AF4", "#44CFFF", "#D4D4D8"), Bright: ansi("#75757D", "#FF8E8E", "#6FE79A", "#FDE047", "#93C5FD", "#C9A4FF", "#75DEFF", "#FFFFFF")},
	{Name: "Dracula", DarkDetails: true, Background: solid(ui.Hex("#282A36")), Foreground: ui.Hex("#F8F8F2"), Accent: solid(ui.Hex("#FF79C6")), Normal: draculaNormal, Bright: draculaBright},
	{Name: "Solarized Light", Background: solid(ui.Hex("#FDF6E3")), Foreground: ui.Hex("#586E75"), Accent: solid(ui.Hex("#66B5A9")), Normal: solLtNormal, Bright: solLtBright},
	{Name: "Solarized Dark", DarkDetails: true, Background: solid(ui.Hex("#002B36")), Foreground: ui.Hex("#F8F8F2"), Accent: solid(ui.Hex("#CB4B16")), Normal: solDarkNormal, Bright: solDarkBright},
	{Name: "Gruvbox Dark", DarkDetails: true, Background: solid(ui.Hex("#282828")), Foreground: ui.Hex("#EBDBB2"), Accent: solid(ui.Hex("#FC802D")), Normal: gruvDkNormal, Bright: gruvDkBright},
	{Name: "Gruvbox Light", Background: solid(ui.Hex("#FBF1C7")), Foreground: ui.Hex("#3C3836"), Accent: solid(ui.Hex("#AD3B14")), Normal: gruvLtNormal, Bright: gruvLtBright},
	// Gradient themes
	{Name: "Cyber Wave", DarkDetails: true,
		Background: vgrad(blend(ui.Hex("#00C2FF"), 0.2, ui.Hex("#000000")), ui.Hex("#000000")),
		Foreground: ui.Hex("#ffffff"), Accent: hgrad(ui.Hex("#007972"), ui.Hex("#7B008F")),
		Normal: darkNormal, Bright: darkBright},
	{Name: "Willow Dream", DarkDetails: true,
		Background: vgrad(ui.Hex("#206169"), ui.Hex("#022F27")),
		Foreground: ui.Hex("#ffffff"), Accent: hgrad(ui.Hex("#F9AEA8"), ui.Hex("#DD6258")),
		Normal: darkNormal, Bright: darkBright},
	{Name: "Fancy Dracula", DarkDetails: true,
		Background: vgrad(ui.Hex("#252630"), ui.Hex("#3D3F4F")),
		Foreground: ui.Hex("#ffffff"), Accent: hgrad(ui.Hex("#BCA1F6"), ui.Hex("#A3E7FC")),
		Normal: draculaNormal, Bright: draculaBright},
	{Name: "Snowy",
		Background: vgrad(ui.Hex("#FFFFFF"), ui.Hex("#DEE6EB")),
		Foreground: ui.Hex("#000000"), Accent: solid(ui.Hex("#647E90")),
		Normal: lightNormal, Bright: lightBright},
	{Name: "Red Rock", DarkDetails: true,
		Background: vgrad(
			blend(ui.Hex("#4C3435"), 0.45, ui.Hex("#211719")),
			blend(ui.Hex("#0D3032"), 0.45, ui.Hex("#211719"))),
		Foreground: ui.Hex("#ffffff"), Accent: solid(ui.Hex("#9F4147")),
		Normal: darkNormal, Bright: darkBright},
	{Name: "Dark City", DarkDetails: true,
		Background: vgrad(
			blend(ui.Hex("#1A363F"), 0.45, ui.Hex("#01181F")),
			blend(ui.Hex("#1A4551"), 0.45, ui.Hex("#01181F"))),
		Foreground: ui.Hex("#ffffff"), Accent: solid(ui.Hex("#E9072D")),
		Normal: darkNormal, Bright: darkBright},
	{Name: "Phenomenon", DarkDetails: true,
		Background: vgrad(ui.Hex("#1A1A26"), ui.Hex("#0E0E12")),
		Foreground: ui.Hex("#FAF9F6"), Accent: solid(ui.Hex("#2E5D9E")),
		Normal: phenNormal, Bright: phenBright},
	{Name: "Jellyfish", DarkDetails: true,
		Background: vgrad(ui.Hex("#182528"), ui.Hex("#1B1718")),
		Foreground: ui.Hex("#ffffff"), Accent: solid(ui.Hex("#538682")),
		Normal: darkNormal, Bright: darkBright},
	{Name: "Koi", DarkDetails: true,
		Background: vgrad(ui.Hex("#2A181B"), ui.Hex("#191214")),
		Foreground: ui.Hex("#ffffff"), Accent: solid(ui.Hex("#FF3131")),
		Normal: darkNormal, Bright: darkBright},
	{Name: "Leafy", DarkDetails: true,
		Background: vgrad(ui.Hex("#0D1C0B"), ui.Hex("#040904")),
		Foreground: ui.Hex("#ffffff"), Accent: solid(ui.Hex("#55972D")),
		Normal: darkNormal, Bright: darkBright},
	{Name: "Marble",
		Background: vgrad(ui.Hex("#ECECEC"), ui.Hex("#D8D8D8")),
		Foreground: ui.Hex("#000000"), Accent: solid(ui.Hex("#585858")),
		Normal: lightNormal, Bright: lightBright},
	{Name: "Pink City",
		Background: vgrad(ui.Hex("#FDF2F8"), ui.Hex("#F4DCE9")),
		Foreground: ui.Hex("#000000"), Accent: solid(ui.Hex("#E10087")),
		Normal: lightNormal, Bright: lightBright},
	{Name: "Solar Flare", DarkDetails: true,
		Background: vgrad(ui.Hex("#19221C"), ui.Hex("#1B1C18")),
		Foreground: ui.Hex("#DDE6EE"), Accent: solid(ui.Hex("#34895C")),
		Normal: flarNormal, Bright: flarBright},
	{Name: "Adeberry", DarkDetails: true, Background: solid(ui.Hex("#1D2022")), Foreground: ui.Hex("#E4EEF5"), Accent: solid(ui.Hex("#6C96B4")),
		Normal: adebNormal, Bright: adebBright},
}

var (
	imageCacheMu sync.Mutex
	imageCache   = map[string]*ui.Bitmap{}
)

// imageAsset decodes a custom theme background image once from disk.
func imageAsset(path string) *ui.Bitmap {
	if path == "" {
		return nil
	}
	imageCacheMu.Lock()
	defer imageCacheMu.Unlock()
	if b, ok := imageCache[path]; ok {
		return b
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := ui.NewBitmap(img)
	imageCache[path] = b
	return b
}

// Custom holds user YAML themes loaded from <config dir>/themes/*.yaml
// (.theme/.yaml/.toml syntax). Unknown files are skipped.
var Custom []*ThemeDef

// LoadCustom reads the themes dir; call once at startup and on a reload.
func LoadCustom(configDir string) {
	Custom = Custom[:0]
	ents, err := os.ReadDir(filepath.Join(configDir, "themes"))
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.IsDir() || !(strings.HasSuffix(e.Name(), ".yaml") || strings.HasSuffix(e.Name(), ".yml")) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(configDir, "themes", e.Name()))
		if err != nil {
			continue
		}
		w, err := ParseYAML(data)
		if err != nil || w == nil {
			continue
		}
		if w.Name == "" {
			w.Name = strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		}
		if w.Image != "" && !filepath.IsAbs(w.Image) {
			w.Image = filepath.Join(configDir, "themes", w.Image)
		}
		Custom = append(Custom, w)
	}
}

// All returns builtins plus custom themes.
func All() []*ThemeDef {
	return append(append([]*ThemeDef{}, Builtins...), Custom...)
}

// Find returns the built-in or custom theme with the name, or nil.
func Find(name string) *ThemeDef {
	for _, w := range All() {
		if strings.EqualFold(w.Name, name) {
			return w
		}
	}
	return nil
}

// Dark is Warp's bundled "Dark" theme resolved, kept for callers that
// have not moved to the settings-driven theme yet.
var Dark = Builtins[0].Resolve()

// Light is the bundled "Light" theme resolved, kept for callers and tests
// that inspect light-mode palette tokens directly.
var Light = Builtins[1].Resolve()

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

	// Design-system pack ANSI palettes sourced verbatim from awesomemygo.dev theme libraries:
	// - Fluent 2 (K0itoyuu/fluentui2-mygo)
	// - Frostyard (frostyard/frostui)
	// - Material 3 (imicola/mygo-md3e baseline #6750A4)
	// - shadcn (mingslife/shadcn-mygo new-york-v4 OKLCH neutral)
	// - Nuxt UI (josexy/nuxt-ui-go Tailwind v4 Emerald + Slate OKLCH)
	// - Mint (HycJack/MintUI)
	// - Tern (Gotta built-in graphite + electric cyan)
	ternDarkNormal   = ansi("#4F4F56", "#FF6B6B", "#4ADE80", "#FACC15", "#60A5FA", "#A86AF4", "#44CFFF", "#D4D4D8")
	ternDarkBright   = ansi("#75757D", "#FF8E8E", "#6FE79A", "#FDE047", "#93C5FD", "#C9A4FF", "#75DEFF", "#FFFFFF")
	ternLightNormal  = ansi("#141518", "#C43215", "#157A47", "#8A6700", "#007099", "#7A3E9D", "#007595", "#D4D4D8")
	ternLightBright  = ansi("#4F4F56", "#E03F1F", "#1F9E5E", "#B38600", "#0088B8", "#9352B8", "#0091B8", "#F7F8FA")
	fluentDkNormal   = ansi("#282828", "#FF99A4", "#6CCB5F", "#FCE100", "#60CDFF", "#C394E8", "#60CCFE", "#E5E5E5")
	fluentDkBright   = ansi("#9D9D9D", "#FFB3BC", "#8AE07E", "#FFEB4D", "#98ECFE", "#DAB8F5", "#98ECFE", "#FFFFFF")
	fluentLtNormal   = ansi("#1B1B1B", "#C42B1C", "#0F7B0F", "#9D5D00", "#005EB7", "#7A3E9D", "#0070CB", "#DADADA")
	fluentLtBright   = ansi("#616161", "#D93E2E", "#1A961A", "#B56D00", "#0078D4", "#9352B8", "#0093F9", "#FFFFFF")
	frostDkNormal    = ansi("#0D2A41", "#E07A72", "#7EDAFA", "#E0B15C", "#47B8EF", "#B8A1E8", "#7EDAFA", "#B6D0DF")
	frostDkBright    = ansi("#3F5A6B", "#F09B94", "#A4E6FC", "#F0CA82", "#7EDAFA", "#D0C0F5", "#A4E6FC", "#EDF8FF")
	frostLtNormal    = ansi("#06111D", "#B0322B", "#076377", "#8A5300", "#0B6EA6", "#6B4FA1", "#076377", "#DFEAF2")
	frostLtBright    = ansi("#3F5A6B", "#C9463E", "#0B7E96", "#A66500", "#1084C7", "#8264BD", "#0B7E96", "#F5F9FC")
	md3DkNormal      = ansi("#2B2930", "#F2B8B5", "#7ADC77", "#FFB951", "#A8C7FA", "#D0BCFF", "#7BD4D4", "#CAC4D0")
	md3DkBright      = ansi("#938F99", "#F9DEDC", "#95F990", "#FFDDB3", "#C2D8FC", "#EADDFF", "#9AEBEB", "#E6E0E9")
	md3LtNormal      = ansi("#1D1B20", "#B3261E", "#157A47", "#855400", "#3258A8", "#6750A4", "#006A6A", "#E6E0E9")
	md3LtBright      = ansi("#49454F", "#C93B32", "#1F9658", "#9E6500", "#426EC7", "#7F67BE", "#008585", "#FEF7FF")
	shadcnDkNormal   = ansi("#262626", "#FF6467", "#00BC7D", "#FE9A00", "#51A2FF", "#AD46FF", "#00D3F2", "#D4D4D4")
	shadcnDkBright   = ansi("#737373", "#FF8A8C", "#05DF72", "#FFB900", "#7DBCFF", "#C67BFF", "#47E3FA", "#FAFAFA")
	shadcnLtNormal   = ansi("#171717", "#E7000B", "#008236", "#BB4D00", "#1447E6", "#7008E7", "#007595", "#E5E5E5")
	shadcnLtBright   = ansi("#737373", "#F54900", "#009966", "#D97706", "#2B6BFF", "#8B2CF5", "#0096B8", "#FAFAFA")
	nuxtDkNormal     = ansi("#1D293D", "#FF6467", "#05DF72", "#FFB900", "#51A2FF", "#A684FF", "#00D3F2", "#E2E8F0")
	nuxtDkBright     = ansi("#90A1B9", "#FF8A8C", "#00D492", "#FCD34D", "#7DBCFF", "#C4AEFF", "#47E3FA", "#F8FAFC")
	nuxtLtNormal     = ansi("#0F172B", "#E7000B", "#008236", "#BB4D00", "#1447E6", "#7008E7", "#007595", "#E2E8F0")
	nuxtLtBright     = ansi("#45556C", "#F54900", "#007A55", "#D97706", "#2B6BFF", "#8B2CF5", "#0096B8", "#F8FAFC")
	mintDkNormal     = ansi("#26262A", "#FF6B6F", "#5FC47C", "#E5A04A", "#5B8DFF", "#B88CFF", "#56C2D6", "#D4D4D8")
	mintDkBright     = ansi("#7A7A86", "#FF8F92", "#7ED696", "#F0B96B", "#9DC0FF", "#CFAEFF", "#80D6E6", "#F4F4F5")
	mintLtNormal     = ansi("#18181B", "#C62B30", "#1F7A3D", "#9A5410", "#2563EB", "#7A3E9D", "#0E7490", "#E4E4E7")
	mintLtBright     = ansi("#64646D", "#DE4045", "#2B944C", "#B56A1E", "#1D4ED8", "#9352B8", "#158BA8", "#FFFFFF")
)

// Pack groups a design-system theme's Dark and Light variants.
type Pack struct {
	ID    string
	Label string
	Dark  *ThemeDef
	Light *ThemeDef
}

// Builtins is every bundled theme, in picker order.
var Builtins = []*ThemeDef{
	// Default Dark & Light themes follow AstraFoundry Sunbeam (warm ink + signature yellow).
	{Name: "Dark", Pack: "sunbeam", DarkDetails: true, Background: solid(ui.Hex("#110F0D")), Foreground: ui.Hex("#FAF8F5"), Accent: solid(ui.Hex("#FFCC00")), AccentText: ui.Hex("#14110F"), Normal: darkNormal, Bright: darkBright},
	{Name: "Light", Pack: "sunbeam", Background: solid(ui.Hex("#FAF8F5")), Foreground: ui.Hex("#14110F"), Accent: solid(ui.Hex("#8A6700")), AccentText: ui.Hex("#FFFFFF"), Normal: lightNormal, Bright: lightBright},
	// Tern (graphite + electric cyan).
	{Name: "Tern", Pack: "tern", DarkDetails: true, Background: solid(ui.Hex("#141518")), Foreground: ui.Hex("#EDEDED"), Accent: solid(ui.Hex("#44CFFF")), AccentText: ui.Hex("#0B1114"), Normal: ternDarkNormal, Bright: ternDarkBright},
	{Name: "Tern Light", Pack: "tern", Background: solid(ui.Hex("#F7F8FA")), Foreground: ui.Hex("#141518"), Accent: solid(ui.Hex("#007099")), AccentText: ui.Hex("#FFFFFF"), Normal: ternLightNormal, Bright: ternLightBright},
	// Fluent 2 (K0itoyuu/fluentui2-mygo).
	{Name: "Fluent 2 Dark", Pack: "fluent", DarkDetails: true, Background: solid(ui.Hex("#202020")), Foreground: ui.Hex("#FFFFFF"), Accent: solid(ui.Hex("#60CCFE")), AccentText: ui.Hex("#000000"), Surface: ui.Hex("#282828"), Border: ui.Hex("#3D3D3D"), Muted: ui.Hex("#C8C8C8"), Radius: 4, Normal: fluentDkNormal, Bright: fluentDkBright},
	{Name: "Fluent 2 Light", Pack: "fluent", Background: solid(ui.Hex("#F3F3F3")), Foreground: ui.Hex("#1B1B1B"), Accent: solid(ui.Hex("#005EB7")), AccentText: ui.Hex("#FFFFFF"), Surface: ui.Hex("#FFFFFF"), Border: ui.Hex("#E5E5E5"), Muted: ui.Hex("#5E5E5E"), Radius: 4, Normal: fluentLtNormal, Bright: fluentLtBright},
	// Frostyard (frostyard/frostui).
	{Name: "Frostyard Dark", Pack: "frostyard", DarkDetails: true, Background: solid(ui.Hex("#06111D")), Foreground: ui.Hex("#EDF8FF"), Accent: solid(ui.Hex("#47B8EF")), AccentText: ui.Hex("#02131F"), Surface: ui.Hex("#0D2A41"), Border: ui.RGBA(162, 222, 255, 0.18), Muted: ui.Hex("#B6D0DF"), Radius: 4, Normal: frostDkNormal, Bright: frostDkBright},
	{Name: "Frostyard Light", Pack: "frostyard", Background: solid(ui.Hex("#F5F9FC")), Foreground: ui.Hex("#06111D"), Accent: solid(ui.Hex("#0B6EA6")), AccentText: ui.Hex("#FFFFFF"), Surface: ui.Hex("#DFEAF2"), Border: ui.RGBA(6, 17, 29, 0.14), Muted: ui.Hex("#3F5A6B"), Radius: 4, Normal: frostLtNormal, Bright: frostLtBright},
	// Material 3 (imicola/mygo-md3e baseline seed #6750A4).
	{Name: "Material 3 Dark", Pack: "md3", DarkDetails: true, Background: solid(ui.Hex("#141218")), Foreground: ui.Hex("#E6E0E9"), Accent: solid(ui.Hex("#D0BCFF")), AccentText: ui.Hex("#381E72"), Surface: ui.Hex("#211F26"), Border: ui.Hex("#49454F"), Muted: ui.Hex("#CAC4D0"), Radius: 12, Normal: md3DkNormal, Bright: md3DkBright},
	{Name: "Material 3 Light", Pack: "md3", Background: solid(ui.Hex("#FEF7FF")), Foreground: ui.Hex("#1D1B20"), Accent: solid(ui.Hex("#6750A4")), AccentText: ui.Hex("#FFFFFF"), Surface: ui.Hex("#F3EDF7"), Border: ui.Hex("#CAC4D0"), Muted: ui.Hex("#49454F"), Radius: 12, Normal: md3LtNormal, Bright: md3LtBright},
	// shadcn (mingslife/shadcn-mygo new-york-v4 neutral OKLCH).
	{Name: "shadcn Dark", Pack: "shadcn", DarkDetails: true, Background: solid(ui.Hex("#0A0A0A")), Foreground: ui.Hex("#FAFAFA"), Accent: solid(ui.Hex("#E5E5E5")), AccentText: ui.Hex("#171717"), Surface: ui.Hex("#262626"), Border: ui.RGBA(255, 255, 255, 0.10), Muted: ui.Hex("#A1A1A1"), Radius: 8, Normal: shadcnDkNormal, Bright: shadcnDkBright},
	{Name: "shadcn Light", Pack: "shadcn", Background: solid(ui.Hex("#FFFFFF")), Foreground: ui.Hex("#0A0A0A"), Accent: solid(ui.Hex("#171717")), AccentText: ui.Hex("#FAFAFA"), Surface: ui.Hex("#F5F5F5"), Border: ui.Hex("#E5E5E5"), Muted: ui.Hex("#737373"), Radius: 8, Normal: shadcnLtNormal, Bright: shadcnLtBright},
	// Nuxt UI (josexy/nuxt-ui-go Tailwind v4 Emerald + Slate OKLCH).
	{Name: "Nuxt Dark", Pack: "nuxt", DarkDetails: true, Background: solid(ui.Hex("#0F172B")), Foreground: ui.Hex("#F8FAFC"), Accent: solid(ui.Hex("#00D492")), AccentText: ui.Hex("#020618"), Surface: ui.Hex("#1D293D"), Border: ui.Hex("#314158"), Muted: ui.Hex("#90A1B9"), Radius: 6, Normal: nuxtDkNormal, Bright: nuxtDkBright},
	{Name: "Nuxt Light", Pack: "nuxt", Background: solid(ui.Hex("#FFFFFF")), Foreground: ui.Hex("#0F172B"), Accent: solid(ui.Hex("#007A55")), AccentText: ui.Hex("#FFFFFF"), Surface: ui.Hex("#F1F5F9"), Border: ui.Hex("#E2E8F0"), Muted: ui.Hex("#45556C"), Radius: 6, Normal: nuxtLtNormal, Bright: nuxtLtBright},
	// Mint (HycJack/MintUI).
	{Name: "Mint Dark", Pack: "mint", DarkDetails: true, Background: solid(ui.Hex("#111113")), Foreground: ui.Hex("#F4F4F5"), Accent: solid(ui.Hex("#5B8DFF")), AccentText: ui.Hex("#0A1020"), Surface: ui.Hex("#1C1C1F"), Border: ui.Hex("#33333A"), Muted: ui.Hex("#A1A1AA"), Radius: 10, Normal: mintDkNormal, Bright: mintDkBright},
	{Name: "Mint Light", Pack: "mint", Background: solid(ui.Hex("#FFFFFF")), Foreground: ui.Hex("#18181B"), Accent: solid(ui.Hex("#2563EB")), AccentText: ui.Hex("#FFFFFF"), Surface: ui.Hex("#F4F4F5"), Border: ui.Hex("#D9D9DE"), Muted: ui.Hex("#64646D"), Radius: 10, Normal: mintLtNormal, Bright: mintLtBright},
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

var packLabels = map[string]string{
	"sunbeam":   "Sunbeam",
	"fluent":    "Fluent 2",
	"frostyard": "Frostyard",
	"md3":       "Material 3",
	"shadcn":    "shadcn",
	"nuxt":      "Nuxt UI",
	"mint":      "Mint",
	"tern":      "Tern",
}

var packOrder = []string{"sunbeam", "fluent", "frostyard", "md3", "shadcn", "nuxt", "mint", "tern"}

// Packs returns the curated Dark+Light design-system theme packs in picker order.
func Packs() []Pack {
	byID := map[string]*Pack{}
	for _, b := range Builtins {
		if b.Pack == "" {
			continue
		}
		pk := byID[b.Pack]
		if pk == nil {
			pk = &Pack{ID: b.Pack, Label: packLabels[b.Pack]}
			if pk.Label == "" {
				pk.Label = b.Pack
			}
			byID[b.Pack] = pk
		}
		if b.DarkDetails {
			pk.Dark = b
		} else {
			pk.Light = b
		}
	}
	out := make([]Pack, 0, len(packOrder))
	for _, id := range packOrder {
		if pk := byID[id]; pk != nil && pk.Dark != nil && pk.Light != nil {
			out = append(out, *pk)
		}
	}
	return out
}

// PackForTheme returns the pack containing the named theme, if any.
func PackForTheme(name string) (Pack, bool) {
	def := Find(name)
	if def == nil || def.Pack == "" {
		return Pack{}, false
	}
	for _, pk := range Packs() {
		if pk.ID == def.Pack {
			return pk, true
		}
	}
	return Pack{}, false
}

// Dark is Warp's bundled "Dark" theme resolved, kept for callers that
// have not moved to the settings-driven theme yet.
var Dark = Builtins[0].Resolve()

// Light is the bundled "Light" theme resolved, kept for callers and tests
// that inspect light-mode palette tokens directly.
var Light = Builtins[1].Resolve()

// Package tuitheme reads the TUI theme file: the colors and styles a terminal
// program draws its interface, markdown and code in, keyed by role. A theme
// generator writes one per theme, and every program on this package reads the
// same file, so one theme change recolors them all.
//
// The format is JSON with three groups, ui, markdown and syntax. A value is
// "#rrggbb", a terminal palette slot from "0" to "15", or a style object of fg,
// bg, bold, italic, underline, strikethrough and dim. The schema published
// beside this package documents every key:
//
//	https://raw.githubusercontent.com/datapointchris/gotermstyle/main/tuitheme/schema/v1.json
//
// A role is a group and a key, such as "ui.selection" or "syntax.keyword.return".
// A key the file leaves out falls back along its dots, then to the built-in
// default. The default is written in palette slots, so a program with no theme
// file draws in the terminal's own 16 colors.
//
// Every program finds the same file through DefaultPath. TUI_THEME_FILE points
// them all at another one, such as a theme under test.
//
// Load a theme once, paint each role through a gotermstyle.Palette, and load it
// again when Notify relays a reload. Load always returns a theme to draw. On an
// error it is the built-in default, and a program reloading keeps its own:
//
//	path, err := tuitheme.DefaultPath()
//	if err != nil {
//		return err
//	}
//	theme, err := tuitheme.Load(path)
//	if err != nil {
//		log.Print(err) // theme is the built-in default
//	}
//	fmt.Println(pal.Paint(theme.Code("ui.selection"), row))
//
//	reloads := make(chan os.Signal, 1)
//	tuitheme.Notify(reloads)
//	for range reloads {
//		if next, err := tuitheme.Load(path); err == nil {
//			theme = next
//		}
//	}
//
// A Theme never changes once loaded, so it is safe to share between goroutines.
package tuitheme

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed default.json
var defaultJSON []byte

// builtIn is the default every lookup ends at.
var builtIn = mustParse(defaultJSON)

// groups are the format's groups. Any other is ignored, so a newer generator
// never breaks an older reader.
var groups = []string{"ui", "markdown", "syntax"}

// Theme is a theme file's roles over the built-in default.
type Theme struct {
	roles map[string]Style
}

// Default is the built-in theme, in the terminal's 16 colors.
func Default() *Theme {
	return &Theme{}
}

// PathEnv names the variable that points every program at another theme file.
const PathEnv = "TUI_THEME_FILE"

// DefaultPath is the theme file a program loads: $TUI_THEME_FILE when set, else
// $XDG_CONFIG_HOME/tui-theme/current.json, else ~/.config/tui-theme/current.json.
// A theme generator installs the current theme at the XDG path. A relative
// XDG_CONFIG_HOME is ignored, as the XDG spec asks.
func DefaultPath() (string, error) {
	if path := os.Getenv(PathEnv); path != "" {
		return path, nil
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("tuitheme: no theme file: %s is unset and %w", PathEnv, err)
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "tui-theme", "current.json"), nil
}

// Load reads the theme file at path, and always returns a theme to draw. A file
// that does not exist is the built-in default with no error, because a terminal
// with no theme file is the ordinary case. On any other error the theme is the
// built-in default too, and a program reloading keeps the theme it has.
func Load(path string) (*Theme, error) {
	if path == "" {
		return Default(), errors.New("tuitheme: no theme file named")
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Default(), fmt.Errorf("tuitheme: %w", err)
	}
	roles, err := parse(data)
	if err != nil {
		return Default(), fmt.Errorf("tuitheme: %s: %w", path, err)
	}
	return &Theme{roles: roles}, nil
}

// Style is what role draws in: the file's value for it or the nearest key along
// its dots, else the built-in default's, else a style that sets nothing.
func (t *Theme) Style(role string) Style {
	if s, ok := lookup(t.roles, role); ok {
		return s
	}
	s, _ := lookup(builtIn, role)
	return s
}

// Code is role's style as an SGR sequence, for gotermstyle.Palette.Paint.
func (t *Theme) Code(role string) string {
	return t.Style(role).Code()
}

// lookup tries role, then role with its last dotted part dropped, stopping at
// the group, so markdown.heading.2 tries markdown.heading but never markdown.
func lookup(roles map[string]Style, role string) (Style, bool) {
	group, key, _ := strings.Cut(role, ".")
	for key != "" {
		if s, ok := roles[group+"."+key]; ok {
			return s, true
		}
		cut := strings.LastIndex(key, ".")
		if cut < 0 {
			break
		}
		key = key[:cut]
	}
	return Style{}, false
}

// styleObject is the colors of a value's object form. An fg or bg it leaves
// out is nil. The object's other keys are the attributes, which parseValue
// reads by name, and a key neither names is ignored.
type styleObject struct {
	Fg *string `json:"fg"`
	Bg *string `json:"bg"`
}

func parse(data []byte) (map[string]Style, error) {
	var file map[string]json.RawMessage
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, err
	}
	roles := map[string]Style{}
	for _, group := range groups {
		raw, ok := file[group]
		if !ok {
			continue
		}
		var keys map[string]json.RawMessage
		if json.Unmarshal(raw, &keys) != nil {
			return nil, fmt.Errorf("%s: %s is not an object of roles", group, raw)
		}
		for key, value := range keys {
			s, err := parseValue(value)
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", group, key, err)
			}
			roles[group+"."+key] = s
		}
	}
	return roles, nil
}

// parseValue names a null as the file writes it, rather than as the "" it
// decodes to.
func parseValue(raw json.RawMessage) (Style, error) {
	if string(raw) == "null" {
		return Style{}, errors.New("null is neither a color nor a style object")
	}
	var color string
	if json.Unmarshal(raw, &color) == nil {
		fg, err := parseColor(color)
		return Style{Fg: fg}, err
	}
	notAValue := fmt.Errorf("%s is neither a color nor a style object", raw)
	var obj styleObject
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || json.Unmarshal(raw, &keys) != nil {
		return Style{}, notAValue
	}
	var style Style
	for _, attr := range attributes {
		if value, ok := keys[attr.name]; ok && json.Unmarshal(value, attr.field(&style)) != nil {
			return Style{}, notAValue
		}
	}
	var err error
	if style.Fg, err = optionalColor(obj.Fg); err != nil {
		return Style{}, fmt.Errorf("fg: %w", err)
	}
	if style.Bg, err = optionalColor(obj.Bg); err != nil {
		return Style{}, fmt.Errorf("bg: %w", err)
	}
	return style, nil
}

// optionalColor reads an fg or bg, which is unset when the object leaves it out.
func optionalColor(s *string) (Color, error) {
	if s == nil {
		return Color{}, nil
	}
	return parseColor(*s)
}

func mustParse(data []byte) map[string]Style {
	roles, err := parse(data)
	if err != nil {
		panic("tuitheme: default.json: " + err.Error())
	}
	return roles
}

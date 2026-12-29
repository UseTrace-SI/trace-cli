package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/UseTrace-SI/trace-desktop/internal/inspect"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	wr "github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed frontend
var frontend embed.FS

//go:embed VERSION
var version string

func (a *App) menu() *menu.Menu {
	m := menu.NewMenu()
	if runtime.GOOS == "darwin" {
		m.Append(menu.AppMenu())
	}
	file := m.AddSubmenu("File")
	signal := func(action string) menu.Callback {
		return func(*menu.CallbackData) { wr.EventsEmit(a.ctx, "command", action) }
	}
	file.AddText("Open repository…", keys.CmdOrCtrl("o"), signal("choose"))
	file.AddText("Refresh history", keys.CmdOrCtrl("r"), signal("reload"))
	file.AddText("Close repository", keys.CmdOrCtrl("w"), signal("close"))
	if runtime.GOOS != "darwin" {
		file.AddSeparator()
		file.AddText("Quit", keys.CmdOrCtrl("q"), func(*menu.CallbackData) { wr.Quit(a.ctx) })
	} else {
		m.Append(menu.EditMenu())
	}
	view := m.AddSubmenu("View")
	view.AddText("Find file", keys.CmdOrCtrl("p"), signal("find"))
	view.AddText("Go to line", keys.CmdOrCtrl("g"), signal("jump"))
	view.AddText("Find in file", keys.CmdOrCtrl("f"), signal("search"))
	view.AddText("Toggle file list", nil, signal("sidebar"))
	view.AddText("Toggle line wrapping", nil, signal("wrap"))
	view.AddSeparator()
	view.AddText("Line history", nil, signal("line"))
	view.AddText("Related tests", nil, signal("graph"))
	view.AddText("Search memory", nil, signal("brain"))
	return m
}

func run() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	root := flag.String("repo", "", "open a Git checkout when the window starts")
	target := flag.String("line", "", "open a listed file at path:line (default repository is the current directory)")
	showVersion := flag.Bool("version", false, "show the application version and exit")
	tools := flag.String("tools", filepath.Dir(exe), "directory containing trace, trace-brain and trace-graph")
	review := flag.Bool("review", false, "restrict this window to committed notes only")
	var allowGPU bool
	if runtime.GOOS == "linux" {
		flag.BoolVar(&allowGPU, "gpu", false, "allow WebKitGTK hardware acceleration on demand")
	}
	flag.Parse()
	if *showVersion {
		fmt.Printf("Trace Desktop %s (%s/%s)\n", strings.TrimSpace(version), runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if flag.NArg() != 0 {
		return fmt.Errorf("use --repo to select a checkout")
	}
	var focus *inspect.Location
	if *target != "" {
		location, err := inspect.ParseLocation(*target)
		if err != nil {
			return err
		}
		focus = &location
		if *root == "" {
			*root = "."
		}
	}
	bin, err := filepath.Abs(*tools)
	if err != nil {
		return err
	}
	assets, err := fs.Sub(frontend, "frontend")
	if err != nil {
		return err
	}
	icon, _ := frontend.ReadFile("frontend/icon.png")
	a := &App{tools: bin, initial: *root, focus: focus, review: *review}
	// This inspector draws text and SVG. Software compositing also works on
	// virtual displays where creating a GPU context can be expensive.
	policy := linux.WebviewGpuPolicyNever
	if allowGPU {
		policy = linux.WebviewGpuPolicyOnDemand
	}
	return wails.Run(&options.App{
		Title: "Trace Desktop", Width: 1400, Height: 890, MinWidth: 940, MinHeight: 620,
		BackgroundColour: options.NewRGB(249, 249, 246),
		Linux:            &linux.Options{ProgramName: "trace-desktop", Icon: icon, WebviewGpuPolicy: policy},
		AssetServer:      &assetserver.Options{Assets: assets},
		OnStartup:        func(ctx context.Context) { a.ctx = ctx },
		OnShutdown:       func(context.Context) { a.Close() },
		Menu:             a.menu(),
		Bind:             []any{a},
	})
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Could not start Trace Desktop.", err)
		os.Exit(1)
	}
}

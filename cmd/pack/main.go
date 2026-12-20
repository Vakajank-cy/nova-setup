// pack makes a Nova Setup installer: the setup program + an app folder + its settings.
//
//	go run ./cmd/pack -stub setup.exe -dir dist/win-unpacked -name Recall -version 1.0.2 \
//	  -exe Recall.exe -icon icon.png -accent "#7c5cff" -out Recall-Setup-1.0.2.exe
package main

import (
	"encoding/base64"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"

	"novasetup/kit"
)

func main() {
	var c kit.Config
	stub := flag.String("stub", "setup.exe", "the Nova Setup program (built from ./cmd/setup)")
	dir := flag.String("dir", "", "folder with the app's files")
	out := flag.String("out", "", "installer to write")
	icon := flag.String("icon", "", "PNG icon shown in the installer")
	license := flag.String("license", "", "license file shown in the installer")
	data := flag.String("data", "", "settings folders, separated by ;  e.g. %APPDATA%\\Recall")
	old := flag.String("old", "", "names of earlier installs to replace, separated by ;")
	types := flag.String("types", "", "document types the app opens: .ext=Name;.ext2=Name2")
	flag.StringVar(&c.ID, "id", "", "unique id, e.g. com.vakajank.recall")
	flag.StringVar(&c.Name, "name", "", "app name")
	flag.StringVar(&c.Version, "version", "", "version")
	flag.StringVar(&c.Exe, "exe", "", "main program in the folder")
	flag.StringVar(&c.Publisher, "publisher", "Vakaris Jonas Jankauskas", "publisher")
	flag.StringVar(&c.Description, "desc", "", "one sentence about the app (English)")
	flag.StringVar(&c.DescriptionLT, "desc-lt", "", "one sentence about the app (Lithuanian)")
	flag.StringVar(&c.DescriptionRU, "desc-ru", "", "one sentence about the app (Russian)")
	flag.StringVar(&c.Accent, "accent", "#7c5cff", "main colour")
	flag.StringVar(&c.Accent2, "accent2", "", "second colour")
	flag.StringVar(&c.URL, "url", "", "web page of the app")
	flag.Parse()
	if *dir == "" || *out == "" || c.Name == "" || c.Exe == "" {
		flag.Usage()
		os.Exit(2)
	}
	if c.ID == "" {
		c.ID = "NovaSetup." + strings.ReplaceAll(c.Name, " ", "")
	}
	if c.Accent2 == "" {
		c.Accent2 = c.Accent
	}
	c.Version = strings.TrimPrefix(c.Version, "v")
	if *icon != "" {
		b, err := os.ReadFile(*icon)
		check(err)
		c.Icon = "data:" + http.DetectContentType(b) + ";base64," + base64.StdEncoding.EncodeToString(b)
	}
	if *license != "" {
		b, err := os.ReadFile(*license)
		check(err)
		c.License = string(b)
	}
	for _, s := range strings.Split(*data, ";") {
		if s = strings.TrimSpace(s); s != "" {
			c.DataDirs = append(c.DataDirs, s)
		}
	}
	for _, s := range strings.Split(*types, ";") {
		if s = strings.TrimSpace(s); s != "" {
			ext, name, _ := strings.Cut(s, "=")
			ext = strings.TrimSpace(ext)
			if !strings.HasPrefix(ext, ".") {
				ext = "." + ext
			}
			c.FileTypes = append(c.FileTypes, kit.FileType{Ext: ext, Name: strings.TrimSpace(name)})
		}
	}
	for _, s := range strings.Split(*old, ";") {
		if s = strings.TrimSpace(s); s != "" {
			c.OldNames = append(c.OldNames, s)
		}
	}
	check(kit.Build(*stub, *dir, c, *out))
	st, _ := os.Stat(*out)
	fmt.Printf("Made %s (%.1f MB)\n", *out, float64(st.Size())/1e6)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "pack:", err)
		os.Exit(1)
	}
}

package scanner

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
)

// The two NFO layouts in real downloads, with the Windows-1252
// apostrophe the Burroughs one carries.
func TestAnNFOIsReadAsASidecar(t *testing.T) {
	burroughs := "General Information\r\n===================\r\n" +
		" Title:                  Tarzan of the Apes\r\n" +
		" Author:                 Edgar Rice Burroughs\r\n" +
		" Read By:                Jamie Reed and Jordan Hale\r\n" +
		" Copyright:              2010\r\n" +
		" Audiobook Copyright:    2010\r\n" +
		" Publisher:              Macmillan Audio\r\n" +
		" Series Name:            Tarzan\r\n" +
		" Position in Series:     1\r\n\r\n" +
		"File Information\r\n================\r\n Number of MP3s:         38\r\n\r\n" +
		"Book Description\r\n================\r\n" +
		"Widely acclaimed for his work completing Walter Scott\x92s Waverley Novels\r\n" +
		"saga, Edgar Rice Burroughs now begins a grand cycle.\r\n\r\n" +
		"Barsoom is a dying world.\r\n"
	sc := ParseNFO([]byte(burroughs))
	if sc == nil {
		t.Fatal("nil")
	}
	if sc.Title != "Tarzan of the Apes" || strings.Join(sc.Authors, ",") != "Edgar Rice Burroughs" ||
		strings.Join(sc.Narrators, ",") != "Jamie Reed and Jordan Hale" || sc.Year != "2010" ||
		sc.Publisher != "Macmillan Audio" || strings.Join(sc.Series, ",") != "Tarzan #1" {
		t.Errorf("sidecar = %+v", sc)
	}
	want := "Widely acclaimed for his work completing Walter Scott's Waverley Novels saga, Edgar Rice Burroughs now begins a grand cycle.\n\nBarsoom is a dying world."
	if sc.Description != want {
		t.Errorf("description = %q", sc.Description)
	}

	adams := "\nLewis Carroll - Alices Adventures In Wonderland\n\n" +
		"Artist....: Lewis Carroll\nAlbum.....: Alices Adventures In Wonderland\n" +
		"Label.....: Macmillan\nCatalogue#: MAB 1269\n"
	sc = ParseNFO([]byte(adams))
	if sc == nil || sc.Title != "Alices Adventures In Wonderland" || sc.Authors[0] != "Lewis Carroll" || sc.Publisher != "Macmillan" {
		t.Errorf("sidecar = %+v", sc)
	}

	if sc := ParseNFO([]byte("Downloaded From example-site\n")); sc != nil {
		t.Errorf("an advert was read as a book: %+v", sc)
	}
}

func TestOneNFOIsTheSidecarAndTwoAreNone(t *testing.T) {
	one := &DirectoryScan{nfos: []*Sidecar{{Title: "A"}}}
	adoptNFO(one)
	if one.Sidecar == nil || one.Sidecar.Title != "A" {
		t.Errorf("one nfo: %+v", one.Sidecar)
	}
	two := &DirectoryScan{nfos: []*Sidecar{{Title: "A"}, {Title: "B"}}}
	adoptNFO(two)
	if two.Sidecar != nil {
		t.Errorf("two nfos chose one: %+v", two.Sidecar)
	}
	abs := &DirectoryScan{Sidecar: &Sidecar{Title: "json"}, nfos: []*Sidecar{{Title: "nfo"}}}
	adoptNFO(abs)
	if abs.Sidecar.Title != "json" {
		t.Errorf("an nfo displaced metadata.json")
	}
}

func writeCue(t *testing.T, body string) string {
	t.Helper()
	return writeTemp(t, "book.cue", []byte(body))
}

// An m4b's chapter sheet: minutes past sixty, frames at 75 a second.
func TestACueSheetTimesItsTracks(t *testing.T) {
	sheet, err := ReadCue(writeCue(t, `FILE "Doctor Ox and Other Stories (Unabridged).m4b" MP4
TRACK 1 AUDIO
  TITLE "Chapter 01"
  INDEX 01 0:0:00
TRACK 2 AUDIO
  TITLE "Chapter 02"
  INDEX 01 75:37:73
`))
	if err != nil || sheet == nil || len(sheet.Files) != 1 || len(sheet.Files[0].Tracks) != 2 {
		t.Fatalf("sheet = %+v, %v", sheet, err)
	}
	got := sheet.Files[0].Tracks[1]
	if got.Title != "Chapter 02" || math.Abs(got.Start-(75*60+37+73.0/75)) > 1e-9 {
		t.Errorf("track = %+v", got)
	}
}

// EAC names the .wav it ripped; the download holds the .flac made from it.
func TestACueSheetFindsItsFileByName(t *testing.T) {
	sheet, err := ReadCue(writeCue(t, `PERFORMER "Lewis Carroll"
TITLE "The Hunting of the Snark [CD5]"
FILE "The Hunting of the Snark [CD5].wav" WAVE
  TRACK 01 AUDIO
    TITLE "Chapter One: Down the Rabbit-Hole"
    INDEX 01 00:00:00
  TRACK 02 AUDIO
    TITLE "They Couldn't Even Catch The Attention"
    INDEX 00 02:59:00
    INDEX 01 03:00:00
`))
	if err != nil || sheet == nil {
		t.Fatalf("sheet = %+v, %v", sheet, err)
	}
	d := DirectoryScan{CueSheets: []CueSheet{*sheet},
		Audio: []MediaFile{{Path: "/a/The Hunting of the Snark [CD4].flac"}, {Path: "/a/The Hunting of the Snark [CD5].flac"}}}
	tracks := d.CueTracksFor("Book/The Hunting of the Snark [CD5].flac")
	if len(tracks) != 2 || tracks[1].Start != 180 || tracks[0].Title != "Chapter One: Down the Rabbit-Hole" {
		t.Errorf("tracks = %+v", tracks)
	}
	if got := d.CueTracksFor("Book/The Hunting of the Snark [CD4].flac"); got != nil {
		t.Errorf("CD4 took CD5's sheet: %+v", got)
	}
}

// `The Rectory Umbrella/Supplement`: one book, the supplement its bonus.
func TestABonusFolderIsTheBooksBonus(t *testing.T) {
	dirs := scanTree(t,
		filepath.Join("Lewis Carroll", "The Rectory Umbrella", "Chapter 1 - The Walrus.mp3"),
		filepath.Join("Lewis Carroll", "The Rectory Umbrella", "Chapter 2 - The Carpenter.mp3"),
		filepath.Join("Lewis Carroll", "The Rectory Umbrella", "Supplement", "Chapter 1 supplement - Henry's notes.mp3"),
		filepath.Join("Lewis Carroll", "The Rectory Umbrella", "Supplement", "Lewis Carroll - outtakes.mp3"),
	)
	if len(dirs) != 1 {
		t.Fatalf("want one book, got %d", len(dirs))
	}
	d := dirs[0]
	if len(d.Audio) != 4 {
		t.Fatalf("audio = %d", len(d.Audio))
	}
	for i, m := range d.Audio {
		if bonus := strings.Contains(m.RelPath, "Supplement"); m.Bonus != bonus || (i < 2) == bonus {
			t.Errorf("%d %s: bonus=%v", i, m.RelPath, m.Bonus)
		}
	}
}

// A Bonus folder with no book beside it is left as found.
func TestABonusFolderAloneIsLeftAlone(t *testing.T) {
	dirs := scanTree(t, filepath.Join("Author", "Book", "Bonus", "interview.mp3"))
	if len(dirs) != 1 || dirs[0].Audio[0].Bonus {
		t.Errorf("dirs = %+v", dirs)
	}
}

func TestBonusFolderNames(t *testing.T) {
	for _, n := range []string{"Supplement", "supplements", "Bonus", "Bonus Material", "Extras", "[Extras]", "Outtakes"} {
		if !IsBonusFolder(n) {
			t.Errorf("%q not a bonus folder", n)
		}
	}
	for _, n := range []string{"Bonus Round", "The Supplement", "Extra Ordinary"} {
		if IsBonusFolder(n) {
			t.Errorf("%q read as a bonus folder", n)
		}
	}
}

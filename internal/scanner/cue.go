package scanner

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// A CUE SHEET IS A CHAPTER LIST.
//
// Two kinds in the downloads that raised this. An m4b ripped whole carries one
// naming its chapters and where each starts:
//
//	FILE "Doctor Ox and Other Stories, Volume 2 ….m4b" MP4
//	TRACK 2 AUDIO
//	  TITLE "Chapter 02"
//	  INDEX 01 75:37:73
//
// and a disc ripped by EAC carries one per disc with the real chapter names —
// "Chapter One: Down the Rabbit-Hole". Without it the first is one file
// with no chapters, and the second is one chapter per DISC.
//
// INDEX is minutes:seconds:frames, 75 frames a second, and the minutes run on
// past sixty rather than rolling into hours.

// CueSheet is one .cue beside a book's audio.
type CueSheet struct {
	// Path is the .cue itself, absolute.
	Path string
	// Files is the audio each FILE line names, in order, with its tracks.
	Files []CueFile
}

// CueFile is one FILE block: the audio it names and the tracks within it.
type CueFile struct {
	Name   string
	Tracks []CueTrack
}

// CueTrack is one chapter: its title and where it starts within its file.
type CueTrack struct {
	Title string
	Start float64
}

var (
	cueFile  = regexp.MustCompile(`(?i)^\s*FILE\s+(?:"([^"]*)"|(\S+))`)
	cueTrack = regexp.MustCompile(`(?i)^\s*TRACK\s+\d+`)
	cueTitle = regexp.MustCompile(`(?i)^\s*TITLE\s+(?:"([^"]*)"|(.+?))\s*$`)
	cueIndex = regexp.MustCompile(`(?i)^\s*INDEX\s+0*1\s+(\d+):(\d{1,2}):(\d{1,2})\s*$`)
)

// ReadCue reads a cue sheet. A sheet with no timed track is nil.
func ReadCue(path string) (*CueSheet, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sheet := &CueSheet{Path: path}
	var file *CueFile
	var track *CueTrack
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		line := nfoText(lines.Bytes())
		switch {
		case cueFile.MatchString(line):
			m := cueFile.FindStringSubmatch(line)
			name := m[1]
			if name == "" {
				name = m[2]
			}
			sheet.Files = append(sheet.Files, CueFile{Name: name})
			file, track = &sheet.Files[len(sheet.Files)-1], nil
		case file == nil:
			// The disc's own TITLE and PERFORMER, above the first FILE.
		case cueTrack.MatchString(line):
			file.Tracks = append(file.Tracks, CueTrack{Start: -1})
			track = &file.Tracks[len(file.Tracks)-1]
		case track != nil && cueTitle.MatchString(line):
			m := cueTitle.FindStringSubmatch(line)
			if m[1] != "" {
				track.Title = strings.TrimSpace(m[1])
			} else {
				track.Title = strings.TrimSpace(m[2])
			}
		case track != nil && cueIndex.MatchString(line):
			m := cueIndex.FindStringSubmatch(line)
			mm, _ := strconv.Atoi(m[1])
			ss, _ := strconv.Atoi(m[2])
			ff, _ := strconv.Atoi(m[3])
			track.Start = float64(mm*60+ss) + float64(ff)/75
		}
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	timed := false
	for i := range sheet.Files {
		kept := sheet.Files[i].Tracks[:0]
		for _, t := range sheet.Files[i].Tracks {
			if t.Start >= 0 {
				kept = append(kept, t)
			}
		}
		sheet.Files[i].Tracks = kept
		timed = timed || len(kept) > 0
	}
	if !timed {
		return nil, nil
	}
	return sheet, nil
}

// CueTracksFor is the chapter list the directory's cue sheets give one audio
// file, or nil. Matched on the name without its extension, because a rip is
// often re-encoded after its cue was written: `FILE "The Hunting of the Snark
// [CD5].wav"` sits beside `The Hunting of the Snark [CD5].flac`. A sheet naming exactly
// one file, beside exactly one audio file, is that file's whatever it says.
func (d DirectoryScan) CueTracksFor(path string) []CueTrack {
	stem := func(p string) string {
		b := filepath.Base(p)
		return strings.ToLower(strings.TrimSuffix(b, filepath.Ext(b)))
	}
	want := stem(path)
	for _, s := range d.CueSheets {
		for _, f := range s.Files {
			if stem(f.Name) == want {
				return f.Tracks
			}
		}
	}
	if len(d.Audio) == 1 && len(d.CueSheets) == 1 && len(d.CueSheets[0].Files) == 1 {
		return d.CueSheets[0].Files[0].Tracks
	}
	return nil
}

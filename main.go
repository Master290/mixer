package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dhowden/tag"
)

type Track struct {
	Path        string
	Title       string
	Artist      string
	Album       string
	TrackNumber int
	Duration    time.Duration
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Usage: mixer <folder> [format]")
		fmt.Println("Formats: flac, wav, mp3, aac, m4a (alac)")
		return
	}

	folderPath := os.Args[1]
	outputFormat := "mp3"
	if len(os.Args) > 2 {
		outputFormat = strings.ToLower(os.Args[2])
	}

	tracks, err := scanFolder(folderPath)
	if err != nil {
		fmt.Printf("Error scanning folder: %v\n", err)
		return
	}

	if len(tracks) == 0 {
		fmt.Println("No audio files found.")
		return
	}

	// sortin dem tracks by track number
	sort.Slice(tracks, func(i, j int) bool {
		return tracks[i].TrackNumber < tracks[j].TrackNumber
	})

	fmt.Printf("Album: %s\n", tracks[0].Album)
	fmt.Printf("Artist: %s\n", tracks[0].Artist)
	fmt.Printf("Found %d tracks\n", len(tracks))

	err = extractCover(tracks[0].Path, filepath.Join(folderPath, "cover.jpg"))
	if err != nil {
		fmt.Printf("Warning: Could not extract cover: %v\n", err)
	}

	err = createMix(tracks, folderPath, outputFormat)
	if err != nil {
		fmt.Printf("Error creating mix: %v\n", err)
		return
	}

	err = createTracklists(tracks, folderPath, outputFormat)
	if err != nil {
		fmt.Printf("Error creating tracklists: %v\n", err)
		return
	}

	fmt.Println("Done!")
}

func scanFolder(folder string) ([]Track, error) {
	var tracks []Track
	files, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}

	for _, file := range files {
		if file.IsDir() {
			continue
		}

		ext := strings.ToLower(filepath.Ext(file.Name()))
		if ext != ".mp3" && ext != ".flac" && ext != ".m4a" && ext != ".wav" {
			continue
		}

		// skip output files
		base := strings.ToLower(file.Name())
		if strings.HasPrefix(base, "mix.") || base == "mixer.cue" || base == "mixer.txt" || base == "cover.jpg" || base == "concat.txt" {
			continue
		}

		path := filepath.Join(folder, file.Name())
		f, err := os.Open(path)
		if err != nil {
			fmt.Printf("Error opening file %s: %v\n", path, err)
			continue
		}

		m, err := tag.ReadFrom(f)
		if err != nil {
			fmt.Printf("Error reading tags for %s: %v\n", path, err)
			f.Close()
			continue
		}
		f.Close()

		trackNum, _ := m.Track()
		if trackNum == 0 {
			// parse if missing
			fmt.Sscanf(file.Name(), "%d", &trackNum)
		}

		// get duration with ffprobe
		duration, err := getDuration(path)
		if err != nil {
			fmt.Printf("Error getting duration for %s: %v\n", path, err)
			continue
		}

		tracks = append(tracks, Track{
			Path:        path,
			Title:       m.Title(),
			Artist:      m.Artist(),
			Album:       m.Album(),
			TrackNumber: trackNum,
			Duration:    duration,
		})
	}

	return tracks, nil
}

func getDuration(path string) (time.Duration, error) {
	cmd := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", path)
	out, err := cmd.Output()
	if err != nil {
		return 0, err
	}
	var seconds float64
	fmt.Sscanf(string(out), "%f", &seconds)
	return time.Duration(seconds * float64(time.Second)), nil
}

func extractCover(audioPath, outputPath string) error {
	cmd := exec.Command("ffmpeg", "-i", audioPath, "-an", "-vcodec", "copy", "-y", outputPath)
	return cmd.Run()
}

func createMix(tracks []Track, folder string, format string) error {
	tempDir := filepath.Join(folder, "temp_mixer")
	os.MkdirAll(tempDir, 0755)
	defer os.RemoveAll(tempDir)

	var flacFiles []string
	fmt.Println("Standardizing tracks (pre-decoding to FLAC)...")
	for i, t := range tracks {
		tempFlac := filepath.Join(tempDir, fmt.Sprintf("track_%03d.flac", i))
		// standardize to 24-bit, 44.1k khz, stereo flac
		cmd := exec.Command("ffmpeg", "-i", t.Path, "-vn", "-c:a", "flac", "-sample_fmt", "s32", "-ar", "44100", "-ac", "2", "-y", tempFlac)
		if err := cmd.Run(); err != nil {
			fmt.Printf("Warning: track %d decoding issue: %v\n", i+1, err)
			// continue anyway at least it won't break the whole mix chain
		}
		flacFiles = append(flacFiles, tempFlac)
	}

	// create concat file for the standardized flacs
	concatListPath := filepath.Join(tempDir, "concat.txt")
	var concatContent strings.Builder
	for _, f := range flacFiles {
		// concat demuxer needs escaping so it doesn't break the concat for some reason you know
		safePath := strings.ReplaceAll(f, "\\", "/")
		safePath = strings.ReplaceAll(safePath, "'", "'\\''")
		concatContent.WriteString(fmt.Sprintf("file '%s'\n", safePath))
	}
	if err := os.WriteFile(concatListPath, []byte(concatContent.String()), 0644); err != nil {
		return err
	}

	outputFile := filepath.Join(folder, "mix."+format)
	if format == "m4a" {
		outputFile = filepath.Join(folder, "mix.m4a")
	}

	os.Remove(outputFile)

	var args []string
	args = append(args, "-f", "concat", "-safe", "0", "-i", concatListPath)

	switch format {
	case "flac":
		args = append(args, "-c:a", "flac")
	case "wav":
		args = append(args, "-c:a", "pcm_s16le")
	case "mp3":
		args = append(args, "-c:a", "libmp3lame", "-q:a", "2")
	case "aac":
		args = append(args, "-c:a", "aac", "-b:a", "256k")
	case "m4a":
		args = append(args, "-c:a", "alac")
	default:
		return fmt.Errorf("unsupported format: %s", format)
	}

	args = append(args, "-y", outputFile)

	fmt.Printf("Joining tracks into final %s mix...\n", format)
	cmd := exec.Command("ffmpeg", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func createTracklists(tracks []Track, folder string, format string) error {
	cueFile := filepath.Join(folder, "mixer.cue")
	txtFile := filepath.Join(folder, "mixer.txt")

	outputName := "mix." + format
	if format == "m4a" {
		outputName = "mix.m4a"
	}

	cueContent := fmt.Sprintf("PERFORMER \"%s\"\nTITLE \"%s\"\nFILE \"%s\" WAVE\n", tracks[0].Artist, tracks[0].Album, outputName)
	txtContent := fmt.Sprintf("Album: %s\nArtist: %s\n\n", tracks[0].Album, tracks[0].Artist)

	currentTime := time.Duration(0)
	for i, t := range tracks {
		minutes := int(currentTime.Minutes())
		seconds := int(currentTime.Seconds()) % 60
		frames := int((currentTime.Seconds() - float64(int(currentTime.Seconds()))) * 75)

		cueContent += fmt.Sprintf("  TRACK %02d AUDIO\n", i+1)
		cueContent += fmt.Sprintf("    TITLE \"%s\"\n", t.Title)
		cueContent += fmt.Sprintf("    PERFORMER \"%s\"\n", t.Artist)
		cueContent += fmt.Sprintf("    INDEX 01 %02d:%02d:%02d\n", minutes, seconds, frames)

		startTime := formatDuration(currentTime)
		endTime := formatDuration(currentTime + t.Duration)
		txtContent += fmt.Sprintf("%02d. %s - %s [%s - %s]\n", i+1, t.Artist, t.Title, startTime, endTime)

		currentTime += t.Duration
	}

	err := os.WriteFile(cueFile, []byte(cueContent), 0644)
	if err != nil {
		return err
	}

	err = os.WriteFile(txtFile, []byte(txtContent), 0644)
	if err != nil {
		return err
	}

	return nil
}

func formatDuration(d time.Duration) string {
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

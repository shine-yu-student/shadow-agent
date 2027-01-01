package notes

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

func previewMedia(parent context.Context, m *Media, a Action) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	args := sandboxArgs("/proc/self/fd/3", "/input")
	args = append(args, "/usr/bin/ffmpeg", "-nostdin", "-v", "error", "-protocol_whitelist", "file,pipe", "-threads", "2")
	if a.Offset > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.3f", float64(a.Offset)/1000))
	}
	args = append(args, "-i", "/input")
	if a.Preset == "frame" {
		args = append(args, "-map", "0:v:0", "-frames:v", "1", "-vf", "scale=960:960:force_original_aspect_ratio=decrease:force_divisible_by=2", "-q:v", "5", "-threads", "2", "-c:v", "mjpeg", "-f", "image2pipe", "pipe:1")
	} else {
		args = append(args, "-map", "0:a:0", "-t", "10", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/unshare", args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.ExtraFiles = []*os.File{m.f}
	p, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		return nil, e
	}
	b, e := io.ReadAll(io.LimitReader(p, MediaFrame+1))
	if e != nil || len(b) > MediaFrame {
		cancel()
	}
	err := cmd.Wait()
	if e != nil {
		return nil, e
	}
	if err == nil && a.Preset == "audio" && len(b) > 0 {
		// A raw PCM pipe has no seekable header. Finalize the actual byte counts here.
		header := make([]byte, 44)
		copy(header, "RIFF")
		copy(header[8:], "WAVEfmt ")
		copy(header[36:], "data")
		le := binary.LittleEndian
		le.PutUint32(header[4:], uint32(len(b)+36))
		le.PutUint32(header[16:], 16)
		le.PutUint16(header[20:], 1)
		le.PutUint16(header[22:], 1)
		le.PutUint32(header[24:], 16000)
		le.PutUint32(header[28:], 32000)
		le.PutUint16(header[32:], 2)
		le.PutUint16(header[34:], 16)
		le.PutUint32(header[40:], uint32(len(b)))
		b = append(header, b...)
	}
	return b, err
}

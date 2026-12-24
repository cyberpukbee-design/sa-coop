package main

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

func codecArgs(encoder string) []string {
	switch encoder {
	case "h264_nvenc":
		return []string{"-c:v", encoder, "-preset", "p1", "-tune", "ull", "-zerolatency", "1", "-profile:v", "baseline"}
	case "h264_amf":
		return []string{"-c:v", encoder, "-usage", "ultralowlatency", "-profile:v", "constrained_baseline"}
	case "h264_qsv":
		return []string{"-c:v", encoder, "-preset", "veryfast", "-async_depth", "1", "-profile:v", "baseline"}
	}
	return []string{"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-profile:v", "baseline"}
}

// ffmpegArgs: the mod's frames on stdin, H.264 in RTP out.
func ffmpegArgs(o options, port int) []string {
	fps, rate := fmt.Sprint(o.fps), fmt.Sprintf("%dk", o.kbps)
	a := []string{"-hide_banner", "-loglevel", "error", "-fflags", "nobuffer", "-probesize", "32",
		"-f", "rawvideo", "-pix_fmt", "bgr0", "-video_size", fmt.Sprintf("%dx%d", o.width, o.height), "-framerate", fps,
		"-use_wallclock_as_timestamps", "1", "-i", "pipe:0", "-an", "-fps_mode", "passthrough", "-vf", "format=yuv420p"}
	a = append(a, codecArgs(o.encoder)...)
	return append(a, "-bf", "0", "-g", fps, "-b:v", rate, "-maxrate", rate, "-bufsize", fmt.Sprintf("%dk", o.kbps/4),
		// each key frame carries the headers, so a phone that lost packets picks up within a second
		"-bsf:v", "dump_extra=freq=keyframe", "-flush_packets", "1", "-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1200", port))
}

// pickEncoder tries the graphics card's encoders on a few frames; the processor's always works.
func pickEncoder(ffmpeg string) string {
	for _, e := range []string{"h264_nvenc", "h264_amf", "h264_qsv"} {
		ctx, stop := context.WithTimeout(context.Background(), 6*time.Second)
		a := append([]string{"-loglevel", "quiet", "-f", "lavfi", "-i", "color=size=1280x720:rate=30", "-frames:v", "8", "-vf", "format=yuv420p"}, codecArgs(e)...)
		cmd := exec.CommandContext(ctx, ffmpeg, append(a, "-bf", "0", "-f", "null", "-")...)
		hideWindow(cmd)
		err := cmd.Run()
		stop()
		if err == nil {
			return e
		}
	}
	return "libx264"
}

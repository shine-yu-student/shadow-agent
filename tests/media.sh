#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
ffmpeg -v error -f lavfi -i testsrc2=size=640x360:rate=1 -frames:v 1 -threads 1 "$fixture/photo.png"
ffmpeg -v error -f lavfi -i anullsrc=r=44100:cl=stereo -t 5 "$fixture/sound.wav"
ffmpeg -v error -f lavfi -i testsrc2=size=640x360:rate=15 -i "$fixture/sound.wav" -t 4 -c:v mpeg4 -b:v 1500k -c:a aac -threads 2 "$fixture/video.mp4"
SHADOW_MULTI_TEST=1 SHADOW_PROJECT_TEST=1 SHADOW_FIXTURES="$fixture" python3 -B tests/test_chain.py

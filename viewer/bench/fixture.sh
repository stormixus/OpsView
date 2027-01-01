set -eu
for size in 960x576 960x480 640x360; do
  ffmpeg -loglevel error -f lavfi -i "testsrc2=size=${size}:rate=30" -frames:v 90 -c:v libx264 -preset fast -tune zerolatency -g 30 -keyint_min 30 -sc_threshold 0 -b:v 490k -maxrate 490k -bufsize 490k -x264-params "nal-hrd=cbr:force-cfr=1" -pix_fmt yuv420p -movflags +empty_moov+frag_every_frame+default_base_moof -an "bench/$size.mp4"
done

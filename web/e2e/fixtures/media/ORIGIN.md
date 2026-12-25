# Media fixtures

`clip.webm` is generated from ffmpeg's own test pattern (320x180, 10 fps, 2 s, VP8, no audio):

```bash
ffmpeg -f lavfi -i testsrc=size=320x180:rate=10:duration=2 -c:v libvpx -b:v 40k -g 20 -an \
  -map_metadata -1 -fflags +bitexact -flags:v +bitexact clip.webm
```

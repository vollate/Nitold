`solid.rar` (RAR5) and `solid.7z` contain two original 11×17 grayscale PNGs:
every sample in `page2.png` is 2, and every sample in `page10.png` is 10.
The fixtures were packed with `rar a -ma5 -s` and `7z a -ms=on`, respectively.
The Go tests read these bytes directly; no external archiver is needed.

from pathlib import Path
import sys
p=Path(sys.argv[1])/'main.blood'
s=p.read_text().replace('1280.0, 800.0','1920.0, 1080.0')
s=s.replace('        while runner.next(mut s, shell, draw, on) {','''        let shown = Vec.filled(36,false)
        while runner.next(mut s, shell, draw, on) {
            for j in 0..36 {
                if shown[j] { Pipe.decoded(j.to_u32()+36); shown[j] = false }
            }''')
s=s.replace('s.tiles[i].frames += 1','s.tiles[i].frames += 1\n                    Pipe.decoded(i.to_u32())').replace('s.tiles[i].frames += jobs[i].frames','s.tiles[i].frames += jobs[i].frames\n                    for _ in 0..jobs[i].frames { Pipe.decoded(i.to_u32()) }')
s=s.replace('s.tiles[i].last = now','s.tiles[i].last = now\n                        if !s.tiles[i].image.is_none() { shown[i] = true }')
assert 'shown[i] = true' in s and 'Pipe.decoded(i.to_u32())' in s
p.write_text(s)

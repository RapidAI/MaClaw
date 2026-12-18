import importlib.util, sys
spec = importlib.util.spec_from_file_location("p16", "build/probe16.py")
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)
g16 = m.glyph16(0x672A)
fb = m.canvas(g16, 1.5, 60, 9)
gl = m.glass(fb)
print("crop", m.crop(gl))
for line in m.art(gl, 55, 3, 24, 24):
    print(line)

CW=CH=360; GLASS=240
bin24=open('buddy/firmware/main/cjk24_cjk.bin','rb').read()
def glyph24(cp):
    off=(cp-0x4E00)*72
    return [[1 if ((bin24[off+r*3]<<16)|(bin24[off+r*3+1]<<8)|bin24[off+r*3+2])&(1<<(23-c)) else 0 for c in range(24)] for r in range(24)]
g=glyph24(0x672A)
def canvas_draw(src,zoom,x,y,cell=24):
    fb=[[0]*CW for _ in range(CH)]
    cell_px=int(round(cell*zoom))
    for dy in range(cell_px):
        sy=int(dy/zoom)
        if sy>=cell: continue
        for dx in range(cell_px):
            sx=int(dx/zoom)
            if sx>=cell: continue
            if src[sy][sx]: fb[y+dy][x+dx]=1
    return fb
for zoom in (1.5,1.25,1.0):
    fb=canvas_draw(g,zoom,60,8)
    rows=[]
    for gy in range(GLASS):
        cy=gy*CH//GLASS
        cx_cols=[gx*CW//GLASS for gx in range(GLASS)]
        # find ink
        if any(fb[cy][c] for c in cx_cols):
            rows.append((gy,cy))
    print('zoom',zoom,'first ink glass rows',rows[:3])
    # sequence of canvas rows used and distinct source rows
    seq=[gy*CH//GLASS for gy in range(GLASS)]
    print(' canvas rows for glass 0..9:',seq[:10])

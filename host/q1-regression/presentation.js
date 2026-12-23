// Loopback only. Keep each draw alive for a compositor frame before releasing
// its context. Never sample discarded buffers after presentation.
async function presentationChecks() {
  const checks = [];
  for (const kind of ['webgl', 'webgl2']) {
    for (const width of [128, 640]) {
      for (const aa of [false, true]) {
        for (const keep of [false, true]) {
          const c = document.createElement('canvas');
          c.width = width;
          c.height = width === 128 ? 128 : 480;
          c.style.cssText = 'position:fixed;left:0;top:0;width:32vw';
          document.body.append(c);
          const row = {kind, width, aa, keep, ok:false};
          checks.push(row);
          let gl;
          try {
            gl = aa && !keep ? c.getContext(kind) :
              c.getContext(kind, {antialias:aa, preserveDrawingBuffer:keep});
            if (!gl) { row.failure = 'create'; continue; }
            const attr = gl.getContextAttributes();
            row.actualAA = attr.antialias;
            row.samples = gl.getParameter(gl.SAMPLES);
            gl.clearColor(0.2, 0.4, 0.8, 1);
            gl.clear(gl.COLOR_BUFFER_BIT);
            const pixel = new Uint8Array(4);
            gl.readPixels(1, 1, 1, 1, gl.RGBA, gl.UNSIGNED_BYTE, pixel);
            await new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)));
            row.lost = gl.isContextLost();
            row.error = gl.getError();
            row.ok = !row.lost && !row.error && attr.preserveDrawingBuffer === keep &&
              pixel.every((v, i) => Math.abs(v - [51,102,204,255][i]) <= 1);
          } catch (_) { row.failure = 'draw'; }
          finally {
            c.remove();
            if (gl && !gl.isContextLost()) gl.getExtension('WEBGL_lose_context')?.loseContext();
          }
        }
      }
    }
  }
  return checks;
}

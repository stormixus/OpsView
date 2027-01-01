const test = require('node:test');
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');
const { readFileSync } = require('node:fs');

test('relay fMP4 decodes to the reference YUV420 frames and reports motion', () => {
  const mod = new WebAssembly.Module(readFileSync(__dirname + '/wasm/opsmedia.wasm'));
  const hash = createHash('sha256');
  let frames = 0, motion = 0;
  function ops_frame(y, ny, u, nu, v, nv, w, h, ys, cs, activity) {
    assert.deepEqual([w,h], [640,360]);
    for (const [ptr,stride,width,height] of [[y,ys,w,h],[u,cs,w/2,h/2],[v,cs,w/2,h/2]]) {
      for (let row = 0; row < height; row++)
        hash.update(new Uint8Array(api.memory.buffer, ptr + row*stride, width));
    }
    frames++;
    if (activity) motion++;
  }
  const api = new WebAssembly.Instance(mod, {env:{ops_frame}}).exports;
  api.__wasm_call_ctors();
  const data = readFileSync(__dirname + '/testdata/relay.mp4');
  const ptr = api.blood_alloc(data.length, 16);
  assert.equal(api.ops_open(ptr, 0), 0n);
  let id;
  for (let i = 0, start = 0; i < data.length;) {
    const tag = data.toString('ascii', i+4, i+8);
    const size = data.readUInt32BE(i);
    assert.ok(size >= 8 && i+size <= data.length);
    i += size;
    if (tag !== 'moov' && tag !== 'mdat') continue;
    const n = i-start;
    new Uint8Array(api.memory.buffer, ptr, n).set(data.subarray(start,i));
    start = i;
    if (!id) {
      id = api.ops_open(ptr,n);
      assert.ok(id);
      assert.equal(api.ops_decode(id,ptr,3,0n,0,0,1,1), -1);
    } else {
      assert.equal(api.ops_decode(id,ptr,n,BigInt(frames*33333),0,0,1,1), 1);
    }
  }
  api.ops_close(id);
  api.blood_free(ptr,data.length);
  assert.equal(frames,90);
  assert.ok(motion > 0);
  // ffmpeg -i media/testdata/relay.mp4 -pix_fmt yuv420p -f rawvideo - | shasum -a 256
  assert.equal(hash.digest('hex'),'80b7c628419b8d6d61dcced1d4a21a223971f2592e4652a8fc2e0c6dde124f61');
});

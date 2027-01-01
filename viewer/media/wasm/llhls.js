// The Blood module parses relay playlists and fMP4. The host handles HTTP,
// cancellation and pacing, sharing one synchronous parser across all channels.
const BloodHLS = (() => {
  let api;
  const encoder = new TextEncoder();
  function read(data, fn) {
    const n = data.byteLength;
    if (!n || n > 16777216) throw Error('invalid media size');
    const p = api.blood_alloc(n,16);
    if (!p) throw Error('allocation');
    try {
      new Uint8Array(api.memory.buffer,p,n).set(new Uint8Array(data));
      return fn(p,n);
    } finally { api.blood_free(p,n); }
  }
  function playlist(text) {
    if (!text.startsWith('#EXTM3U') || text.length > 262144) throw Error('invalid playlist');
    const parts = [], segments = [];
    let init, variant, seq = 0, index = 0, duration = 0;
    for (const s of text.split(/\r?\n/)) {
      if (!s) continue;
      const tag = read(encoder.encode(s), (p,n) => api.ops_line(p,n));
      const kind = Number(tag >> 32n), value = Number(tag & 0xffffffffn);
      const uri = s.slice(value >>> 16,value & 65535);
      if (kind === 2) variant = true;
      if (kind === 3) seq = value;
      if (kind === 4) init = uri;
      if (kind === 7 || s.startsWith('#EXT-X-DISCONTINUITY')) throw Error('unsupported HLS');
      if (s.startsWith('#EXTINF:')) duration = parseFloat(s.slice(8));
      if (kind === 5 || kind === 6) {
        parts.push({uri, seq, index:index++, key:kind===5, duration:parseFloat(s.split('DURATION=')[1])});
      }
      if (kind === 1) {
        if (variant) return {variant:s};
        segments.push({uri:s, seq:seq++, index:0, key:true, duration});
        index = 0;
      }
    }
    return {init,parts,segments,seq,index,block:text.includes('CAN-BLOCK-RELOAD=YES')};
  }
  function units(data) {
    return read(data,(p,n) => {
      const out = [];
      for (let i=0; i<=1024; i++) {
        const span = api.ops_unit(p,n,i);
        if (!span) break;
        const offset = Number(span >> 32n);
        out.push(data.slice(offset,offset+Number(span & 0xffffffffn)));
      }
      if (!out.length || out.length > 1024) throw Error('unsupported HLS fragment');
      return out;
    });
  }
  function socket(url, binary) {
    if (!api) {
      api = new WebAssembly.Instance(new WebAssembly.Module(binary),{env:{ops_frame(){}}}).exports;
      api.__wasm_call_ctors();
    }
    const ctrl = new AbortController(), signal = ctrl.signal;
    const stream = {close: () => ctrl.abort()};
    async function get(path) {
      if (!/^[a-zA-Z0-9_.-]+\.(m3u8|mp4)(\?_HLS_msn=\d+&_HLS_part=\d+)?$/.test(path))
        throw Error('unexpected relay path');
      const r = await fetch(new URL(path,url),{signal,cache:'no-store',redirect:'error'});
      if (!r.ok) throw Error('HTTP '+r.status);
      return r;
    }
    const wait = ms => new Promise(resolve => setTimeout(resolve,ms));
    async function run() {
      let path = 'index.m3u8', init, last, partial, query = '', due = 0;
      while (!signal.aborted) {
        const list = playlist(await (await get(path+query)).text());
        if (list.variant && path === 'index.m3u8') { path=list.variant; continue; }
        if (!list.init || (init && init !== list.init)) throw Error('changed HLS map');
        if (!init) {
          init = list.init;
          partial = !!list.parts.length;
          stream.onmessage({data:await (await get(init)).arrayBuffer()});
        }
        const entries = partial ? list.parts : list.segments;
        let start = last ? entries.findIndex(e => e.seq === last.seq && e.index === last.index)+1
                         : entries.findLastIndex(e => e.key);
        if (start < 0 || (last && !start)) throw Error('lost HLS window');
        for (const item of entries.slice(start)) {
          const frames = units(await (await get(item.uri)).arrayBuffer());
          if (!(item.duration > 0 && item.duration <= 10)) throw Error('invalid duration');
          due = Math.max(due,performance.now());
          for (const data of frames) {
            if (signal.aborted) return;
            if (due > performance.now()) await wait(due-performance.now());
            if (signal.aborted) return;
            stream.onmessage({data,raw:true});
            due += 1000*item.duration/frames.length;
          }
          last = item;
        }
        if (partial && list.block) query = '?_HLS_msn='+list.seq+'&_HLS_part='+list.index;
        else if (start === entries.length) await wait(200);
      }
    }
    run().catch(() => { if (!signal.aborted) stream.onerror(); });
    return stream;
  }
  return {socket};
})();

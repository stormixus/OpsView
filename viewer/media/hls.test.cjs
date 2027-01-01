const test = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const vm = require('node:vm');

function box(tag, ...parts) {
  const b = Buffer.concat([Buffer.alloc(8),...parts]);
  b.writeUInt32BE(b.length);
  b.write(tag,4);
  return b;
}
function fragment(a,b) {
  const trun = Buffer.alloc(28);
  [0x301,2,60,3000,1,3000,2].forEach((v,i)=>trun.writeUInt32BE(v,i*4));
  return Buffer.concat([box('moof',box('traf',box('trun',trun))),box('mdat',Buffer.from([a,b,b]))]);
}

for (const low of [true,false]) {
  test(low ? 'LL-HLS advances parts without replay and aborts blocking reload' : 'HLS reads all moofs in a complete segment',async () => {
    const root = 'https://relay.invalid/surv/dvr1_ch1/';
    const calls = [];
    let signal;
    const fetch = async (url,opts) => {
      signal = opts.signal;
      const name = url.href.slice(root.length);
      calls.push(name);
      if (name === 'index.m3u8') return new Response('#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=123\nmedia.m3u8');
      if (name === 'init.mp4') return new Response(new Uint8Array([0]));
      if (name === 'seg.mp4') return new Response(Buffer.concat([fragment(1,2),fragment(3,4)]));
      if (name === 'a.mp4') return new Response(fragment(1,2));
      if (name === 'b.mp4') return new Response(fragment(3,4));
      const header = '#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:42\n#EXT-X-MAP:URI="init.mp4"\n';
      if (!low) return new Response(header+'#EXTINF:0.04,\nseg.mp4');
      if (calls.length > 5) return new Promise(()=>{});
      return new Response(header+'#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES\n'+
        '#EXT-X-PART:DURATION=0.02,URI="a.mp4",INDEPENDENT=YES\n'+
        (name.includes('?') ? '#EXT-X-PART:DURATION=0.02,URI="b.mp4"\n':''));
    };
    const hls = vm.runInNewContext(readFileSync(__dirname+'/wasm/llhls.js','utf8')+'\nBloodHLS',
      {URL,fetch,TextEncoder,AbortController,performance,setTimeout});
    const s = hls.socket(root+'index.m3u8',readFileSync(__dirname+'/wasm/opsmedia.wasm'));
    const frames = [];
    try {
      await new Promise((resolve,reject)=>{
        const timer = setTimeout(()=>reject(Error('timeout')),2000);
        s.onmessage = ({data}) => {
          frames.push([...new Uint8Array(data)]);
          if (frames.length === 5) {clearTimeout(timer);resolve();}
        };
        s.onerror = () => {clearTimeout(timer);reject(Error('unexpected fallback'));};
      });
      assert.deepEqual(frames,[[0],[1],[2,2],[3],[4,4]]);
      if (low) assert.ok(calls.includes('media.m3u8?_HLS_msn=42&_HLS_part=1'));
    } finally {s.close();}
    assert.ok(signal.aborted);
  });
}

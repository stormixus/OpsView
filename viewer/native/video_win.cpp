// Optional Windows Media Foundation H.264 decoder. All COM resources are
// released explicitly before unloading. Each channel has one worker at a time.
#define NOMINMAX
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <d3d11.h>
#include <d3d10.h>
#include <dxgi1_6.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mferror.h>
#include <mftransform.h>
#include <wmcodecdsp.h>
#include <wrl/client.h>
#include <stdint.h>
using Microsoft::WRL::ComPtr;

namespace {
ComPtr<IMFDXGIDeviceManager> manager;
bool started;
CO_MTA_USAGE_COOKIE mta;
struct Apartment {
    HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    ~Apartment() { if (SUCCEEDED(hr)) CoUninitialize(); }
};
#define TRY(expr) do { if (FAILED(expr)) return false; } while (0)

bool setup() {
    ComPtr<IDXGIFactory6> factory;
    TRY(CreateDXGIFactory1(IID_PPV_ARGS(&factory)));
    ComPtr<IDXGIAdapter1> adapter;
    TRY(factory->EnumAdapterByGpuPreference(0, DXGI_GPU_PREFERENCE_MINIMUM_POWER, IID_PPV_ARGS(&adapter)));
    DXGI_ADAPTER_DESC1 desc{};
    TRY(adapter->GetDesc1(&desc));
    if (desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) return false;
    ComPtr<ID3D11Device> device;
    TRY(D3D11CreateDevice(adapter.Get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr, D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
        nullptr, 0, D3D11_SDK_VERSION, &device, nullptr, nullptr));
    ComPtr<ID3D11VideoDevice> video;
    TRY(device.As(&video));
    BOOL nv12 = FALSE;
    TRY(video->CheckVideoDecoderFormat(&D3D11_DECODER_PROFILE_H264_VLD_NOFGT, DXGI_FORMAT_NV12, &nv12));
    if (!nv12) return false;
    ComPtr<ID3D10Multithread> threads;
    TRY(device.As(&threads));
    threads->SetMultithreadProtected(TRUE);
    TRY(CoIncrementMTAUsage(&mta));
    TRY(MFStartup(MF_VERSION, MFSTARTUP_LITE));
    started = true;
    UINT token;
    TRY(MFCreateDXGIDeviceManager(&token, &manager));
    TRY(manager->ResetDevice(device.Get(), token));
    return true;
}

struct Channel {
    ComPtr<IMFTransform> decoder;
    ComPtr<IMF2DBuffer> frame;
    UINT32 w = 0, h = 0;
    LONGLONG time = 0;
    unsigned waiting = 0;

    bool format() {
        for (DWORD i=0; i<32; ++i) {
            ComPtr<IMFMediaType> type;
            TRY(decoder->GetOutputAvailableType(0, i, &type));
            GUID id{};
            if (FAILED(type->GetGUID(MF_MT_SUBTYPE,&id)) || id != MFVideoFormat_NV12) continue;
            TRY(decoder->SetOutputType(0, type.Get(), 0));
            TRY(MFGetAttributeSize(type.Get(), MF_MT_FRAME_SIZE, &w, &h));
            return w && h && !(w%2) && !(h%2) && w<=4096 && h<=2304;
        }
        return false;
    }
    bool open() {
        TRY(CoCreateInstance(CLSID_CMSH264DecoderMFT,nullptr,CLSCTX_INPROC_SERVER,IID_PPV_ARGS(&decoder)));
        ComPtr<IMFAttributes> attrs;
        TRY(decoder->GetAttributes(&attrs));
        UINT32 aware=0;
        TRY(attrs->GetUINT32(MF_SA_D3D11_AWARE,&aware));
        if (!aware) return false;
        attrs->SetUINT32(MF_LOW_LATENCY,TRUE);
        TRY(decoder->ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER,reinterpret_cast<ULONG_PTR>(manager.Get())));
        ComPtr<IMFMediaType> type;
        TRY(MFCreateMediaType(&type));
        TRY(type->SetGUID(MF_MT_MAJOR_TYPE,MFMediaType_Video));
        TRY(type->SetGUID(MF_MT_SUBTYPE,MFVideoFormat_H264));
        TRY(type->SetUINT32(MF_MT_INTERLACE_MODE,MFVideoInterlace_MixedInterlaceOrProgressive));
        TRY(decoder->SetInputType(0,type.Get(),0));
        if (!format()) return false;
        TRY(decoder->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING,0));
        TRY(decoder->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM,0));
        return true;
    }
    bool feed(const BYTE* data, DWORD len, bool& ready) {
        if (!decoder && !open()) return false;
        ComPtr<IMFMediaBuffer> buffer;
        TRY(MFCreateMemoryBuffer(len,&buffer));
        BYTE* dst=nullptr;
        TRY(buffer->Lock(&dst,nullptr,nullptr));
        memcpy(dst,data,len);
        TRY(buffer->Unlock());
        TRY(buffer->SetCurrentLength(len));
        ComPtr<IMFSample> sample;
        TRY(MFCreateSample(&sample));
        TRY(sample->AddBuffer(buffer.Get()));
        TRY(sample->SetSampleTime(time));
        TRY(sample->SetSampleDuration(333333));
        time+=333333;
        TRY(decoder->ProcessInput(0,sample.Get(),0));
        for (int n=0; n<8; ++n) {
            MFT_OUTPUT_DATA_BUFFER out{};
            DWORD status=0;
            HRESULT hr=decoder->ProcessOutput(0,1,&out,&status);
            if (out.pEvents) out.pEvents->Release();
            ComPtr<IMFSample> result;
            result.Attach(out.pSample);
            if (hr==MF_E_TRANSFORM_NEED_MORE_INPUT) return ready || ++waiting<=12;
            if (hr==MF_E_TRANSFORM_STREAM_CHANGE) {
                frame.Reset();
                ready=false;
                if (!format()) return false;
                continue;
            }
            if (FAILED(hr) || !result) return false;
            ComPtr<IMFMediaBuffer> b;
            TRY(result->GetBufferByIndex(0,&b));
            ComPtr<IMFDXGIBuffer> dx;
            TRY(b.As(&dx));
            ComPtr<ID3D11Texture2D> texture;
            TRY(dx->GetResource(IID_PPV_ARGS(&texture)));
            D3D11_TEXTURE2D_DESC td{};
            texture->GetDesc(&td);
            if (!(td.BindFlags&D3D11_BIND_DECODER) || td.Format!=DXGI_FORMAT_NV12) return false;
            TRY(b.As(&frame));
            ready=true;
            waiting=0;
        }
        return false;
    }
} channels[4];
}

// Dispatch through a single optional DLL export so Windows N can still start.
extern "C" __declspec(dllexport) int ops_video_win(unsigned op,unsigned slot,BYTE* bytes,size_t len) {
    Apartment com;
    if (FAILED(com.hr) && com.hr!=RPC_E_CHANGED_MODE) return -1;
    if (op==0) return setup()?1:-1;
    if (op==4) {
        for(auto& c:channels) c=Channel{};
        manager.Reset();
        if(started) MFShutdown();
        if (mta) CoDecrementMTAUsage(mta);
        mta=nullptr;
        started=false;
        return 0;
    }
    if (!manager || slot>=4) return -1;
    Channel& c=channels[slot];
    if (op==1) { c=Channel{}; return 0; }
    if (op==2 && len>0 && len<=16*1024*1024) {
        bool ready=false;
        if (!c.feed(bytes,static_cast<DWORD>(len),ready)) return -1;
        return ready ? static_cast<int>((c.w<<16)|c.h) : 0;
    }
    if (op==3 && c.frame && len==c.w*c.h*3/2) {
        DWORD need=0;
        if (FAILED(c.frame->GetContiguousLength(&need)) || need!=len) return -1;
        HRESULT hr=c.frame->ContiguousCopyTo(bytes,need);
        c.frame.Reset();
        return SUCCEEDED(hr)?1:-1;
    }
    return -1;
}

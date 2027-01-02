// stdin is the private anonymous pipe inherited from the viewer. Never
// block the UI turn while waiting for a partial frame.
#include <stdint.h>
#ifdef _WIN32
#include <windows.h>
int32_t ops_read(uint8_t *p, uint64_t n) {
    HANDLE h = GetStdHandle(STD_INPUT_HANDLE);
    DWORD avail, got;
    if (!PeekNamedPipe(h, NULL, 0, NULL, &avail, NULL)) return -1;
    if (!avail) return 0;
    return ReadFile(h,p,avail < n ? avail : (DWORD)n,&got,NULL) ? (int32_t)got : -1;
}
#else
#include <poll.h>
#include <unistd.h>
#include <errno.h>
int32_t ops_read(uint8_t *p, uint64_t n) {
    struct pollfd f = {0,POLLIN,0};
    if (poll(&f,1,0) <= 0) return 0;
    ssize_t got = read(0,p,n);
    if (got < 0 && errno == EINTR) return 0;
    return got > 0 ? (int32_t)got : -1;
}
#endif

// One byte per active WebRTC tile per second. No pixels return to the host.
void ops_decoded(uint32_t slot) {
    uint8_t byte = (uint8_t)(slot + 128);
#ifdef _WIN32
    DWORD n;
    WriteFile(GetStdHandle(STD_OUTPUT_HANDLE), &byte, 1, &n, NULL);
#else
    (void)write(STDOUT_FILENO, &byte, 1);
#endif
}

// One short newline-delimited command at a time on the UI thread.
void ops_send(const uint8_t *p, uint64_t len) {
    while (len) {
#ifdef _WIN32
        DWORD n;
        if (!WriteFile(GetStdHandle(STD_OUTPUT_HANDLE), p, (DWORD)len, &n, NULL)) return;
#else
        ssize_t n = write(STDOUT_FILENO, p, len);
        if (n < 0 && errno == EINTR) continue;
#endif
        if (n <= 0) return;
        p += n;
        len -= n;
    }
}

// The UI thread loads/unloads outside worker batches. Workers own disjoint slots.
#ifdef _WIN32
static HMODULE video_module;
static int (*video_call)(unsigned, unsigned, uint8_t *, size_t);
#endif
int32_t ops_video(unsigned op, unsigned slot, uint8_t *data, size_t len) {
#ifdef _WIN32
    if (op == 0 && !video_module) {
        video_module = LoadLibraryExW(L"opsview-video.dll", NULL, LOAD_LIBRARY_SEARCH_APPLICATION_DIR | LOAD_LIBRARY_SEARCH_SYSTEM32);
        if (video_module) video_call = (void *)GetProcAddress(video_module, "ops_video_win");
    }
    int result = video_call ? video_call(op, slot, data, len) : -1;
    if (op == 4 && video_module) {
        video_call = NULL;
        FreeLibrary(video_module);
        video_module = NULL;
    }
    return result;
#else
    return -1;
#endif
}

// The Blood UI runs in a separate process. Scope the activity to this
// process and to live playback, without preventing display or system sleep.
// Called only on the UI thread. The common FFI translation unit is C.
#ifdef __APPLE__
#include <objc/message.h>
#include <objc/runtime.h>
static id playback_token;
static id noarg(id obj, const char *name) {
    return ((id (*)(id, SEL))objc_msgSend)(obj, sel_registerName(name));
}
#endif
void ops_activity(uint32_t active) {
#ifdef __APPLE__
    if (!!active == !!playback_token) return;
    id proc = noarg((id)objc_getClass("NSProcessInfo"), "processInfo");
    if (active) {
        id reason = ((id (*)(id, SEL, const char *))objc_msgSend)(
            (id)objc_getClass("NSString"), sel_registerName("stringWithUTF8String:"), "OpsView live playback");
        // NSActivityUserInitiatedAllowingIdleSystemSleep
        const unsigned long options = 0xffffffUL & ~(1UL << 20);
        id token = ((id (*)(id, SEL, unsigned long, id))objc_msgSend)(
            proc, sel_registerName("beginActivityWithOptions:reason:"), options, reason);
        playback_token = noarg(token, "retain");
    } else {
        ((void (*)(id, SEL, id))objc_msgSend)(proc, sel_registerName("endActivity:"), playback_token);
        ((void (*)(id, SEL))objc_msgSend)(playback_token, sel_registerName("release"));
        playback_token = nil;
    }
#else
    (void)active;
#endif
}

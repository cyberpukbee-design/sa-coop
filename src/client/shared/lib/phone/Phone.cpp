#include "shared/lib/phone/Phone.h"

#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
#include <d3d9.h>

#include <atomic>
#include <condition_variable>
#include <cstring>
#include <mutex>
#include <thread>
#include <vector>

#include "common/lib/log/Log.h"
#include "shared/game/Game.h"

namespace coop::phone {
namespace {

#pragma pack(push, 1)
struct Input {
    char magic[4];
    uint32_t seq, buttons;
    int16_t lx, ly, rx, ry;
    int32_t lookX, lookY;
};
struct Head {
    char magic[4];
    uint32_t flags, w, h;
};
#pragma pack(pop)
static_assert(sizeof(Input) == 28 && sizeof(Head) == 16);

bool g_on = false;
int g_port = 0, g_role = 0, g_w = 0, g_h = 0;
std::atomic<uint32_t> g_flags{0}, g_fps{0};
std::atomic<bool> g_quit{false}, g_linked{false};

std::mutex g_inLock;
Input g_in{};
int32_t g_takenX = 0, g_takenY = 0;
bool g_first = true;  // the totals of a new link are where the camera starts from, no turn

std::mutex g_outLock;
std::condition_variable g_outWake;
std::vector<uint8_t> g_frame;  // the last one drawn: a slow link skips frames, it does not queue them
bool g_frameNew = false;

IDirect3DSurface9 *g_plain = nullptr, *g_target = nullptr, *g_sys = nullptr;
UINT g_plainW = 0, g_plainH = 0;
D3DFORMAT g_format = D3DFMT_UNKNOWN;

bool SendAll(SOCKET s, const void* data, size_t n) {
    auto* p = (const char*)data;
    while (n) {
        int k = send(s, p, (int)(n > 1 << 20 ? 1 << 20 : n), 0);
        if (k <= 0) return false;
        p += k, n -= (size_t)k;
    }
    return true;
}

void Receive(SOCKET s) {
    Input in;
    size_t have = 0;
    for (;;) {
        int k = recv(s, (char*)&in + have, (int)(sizeof in - have), 0);
        if (k <= 0) break;
        if ((have += (size_t)k) < sizeof in) continue;
        have = 0;
        if (!memcmp(in.magic, "SAF1", 4)) {
            g_fps = in.seq;
        } else if (!memcmp(in.magic, "SAP1", 4)) {
            std::lock_guard lock(g_inLock);
            g_in = in;
            if (g_first) g_takenX = in.lookX, g_takenY = in.lookY, g_first = false;
        }
    }
    g_linked = false;
    std::lock_guard lock(g_outLock);
    g_outWake.notify_all();
}

void Link() {
    WSADATA wsa;
    WSAStartup(MAKEWORD(2, 2), &wsa);
    std::vector<uint8_t> frame;
    while (!g_quit) {
        SOCKET s = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
        sockaddr_in a{};
        a.sin_family = AF_INET;
        a.sin_port = htons((u_short)g_port);
        a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        if (s == INVALID_SOCKET || connect(s, (sockaddr*)&a, sizeof a) != 0) {
            if (s != INVALID_SOCKET) closesocket(s);
            Sleep(500);
            continue;
        }
        int on = 1, buffer = 256 << 10;
        setsockopt(s, IPPROTO_TCP, TCP_NODELAY, (const char*)&on, sizeof on);
        setsockopt(s, SOL_SOCKET, SO_SNDBUF, (const char*)&buffer, sizeof buffer);
        {
            std::lock_guard lock(g_inLock);
            g_in = Input{};
            g_takenX = g_takenY = 0;
            g_first = true;
        }
        g_linked = true;
        std::thread in(Receive, s);
        Head hello{{'S', 'A', 'H', '1'}, (uint32_t)g_role, 0, 0};
        bool ok = SendAll(s, &hello, sizeof hello);
        while (ok && g_linked && !g_quit) {
            bool have;
            {
                std::unique_lock lock(g_outLock);
                g_outWake.wait_for(lock, std::chrono::milliseconds(150), [] { return g_frameNew || !g_linked || g_quit; });
                if ((have = g_frameNew)) frame.swap(g_frame), g_frameNew = false;
            }
            Head h{{'S', 'A', have ? 'V' : 'S', '1'}, g_flags, have ? (uint32_t)g_w : 0, have ? (uint32_t)g_h : 0};
            ok = SendAll(s, &h, sizeof h) && (!have || SendAll(s, frame.data(), frame.size()));
        }
        shutdown(s, SD_BOTH);
        in.join();
        closesocket(s);
        g_fps = 0;
        std::lock_guard lock(g_inLock);
        g_in = Input{};  // every button let go
        g_takenX = g_takenY = 0;
    }
}

template <typename T>
void Drop(T*& p) {
    if (p) p->Release();
    p = nullptr;
}

bool MakeSurfaces(IDirect3DDevice9* dev, const D3DSURFACE_DESC& d) {
    if (g_target && g_format == d.Format && g_plainW == d.Width && g_plainH == d.Height) return true;
    DropSurfaces();
    g_format = d.Format, g_plainW = d.Width, g_plainH = d.Height;
    // a multisampled buffer is resolved at its own size first, and scaled after
    bool ok = d.MultiSampleType == D3DMULTISAMPLE_NONE ||
              SUCCEEDED(dev->CreateRenderTarget(d.Width, d.Height, d.Format, D3DMULTISAMPLE_NONE, 0, FALSE, &g_plain, nullptr));
    ok = ok && SUCCEEDED(dev->CreateRenderTarget((UINT)g_w, (UINT)g_h, d.Format, D3DMULTISAMPLE_NONE, 0, FALSE, &g_target, nullptr)) &&
         SUCCEEDED(dev->CreateOffscreenPlainSurface((UINT)g_w, (UINT)g_h, d.Format, D3DPOOL_SYSTEMMEM, &g_sys, nullptr));
    if (!ok) DropSurfaces();
    return ok;
}

int16_t On(uint32_t buttons, int bit) { return buttons >> bit & 1 ? 255 : 0; }
int16_t Stick(int16_t v) { return v < -127 ? -127 : v > 127 ? 127 : v; }

}  // namespace

void Start(int port, int role, int width, int height) {
    if (port <= 0 || g_on) return;
    g_port = port, g_role = role, g_w = width & ~1, g_h = height & ~1;
    g_on = true;
    LOGI("Phone: role %d, %dx%d through port %d", role, g_w, g_h, port);
    std::thread(Link).detach();
}

void Stop() {
    g_quit = true;
    g_outWake.notify_all();
}

bool Plays() { return g_on && g_role == 1; }
void SetFlags(uint32_t f) { g_flags = f; }

void DropSurfaces() {
    Drop(g_plain);
    Drop(g_target);
    Drop(g_sys);
}

void SendPicture() {
    uint32_t fps = g_fps;
    if (!g_on || !g_linked || !fps) return;
    static double due = 0;
    LARGE_INTEGER now, freq;
    QueryPerformanceCounter(&now);
    QueryPerformanceFrequency(&freq);
    double t = (double)now.QuadPart / (double)freq.QuadPart, step = 1.0 / fps;
    if (t < due - 0.003) return;
    due = due < t - step ? t + step : due + step;

    auto* dev = (IDirect3DDevice9*)game::D3DDevice();
    if (!dev || dev->TestCooperativeLevel() != D3D_OK) return;
    IDirect3DSurface9* back = nullptr;
    D3DSURFACE_DESC d;
    if (SUCCEEDED(dev->GetBackBuffer(0, 0, D3DBACKBUFFER_TYPE_MONO, &back)) && SUCCEEDED(back->GetDesc(&d)) &&
        (d.Format == D3DFMT_X8R8G8B8 || d.Format == D3DFMT_A8R8G8B8) && MakeSurfaces(dev, d)) {
        IDirect3DSurface9* from = back;
        if (g_plain) {
            dev->StretchRect(back, nullptr, g_plain, nullptr, D3DTEXF_NONE);
            from = g_plain;
        }
        bool same = d.Width == (UINT)g_w && d.Height == (UINT)g_h;
        D3DLOCKED_RECT lr;
        if (SUCCEEDED(dev->StretchRect(from, nullptr, g_target, nullptr, same ? D3DTEXF_NONE : D3DTEXF_LINEAR)) &&
            SUCCEEDED(dev->GetRenderTargetData(g_target, g_sys)) && SUCCEEDED(g_sys->LockRect(&lr, nullptr, D3DLOCK_READONLY))) {
            {
                std::lock_guard lock(g_outLock);
                size_t row = (size_t)g_w * 4;
                g_frame.resize(row * (size_t)g_h);
                for (int y = 0; y < g_h; ++y) memcpy(g_frame.data() + row * (size_t)y, (uint8_t*)lr.pBits + (size_t)lr.Pitch * (size_t)y, row);
                g_frameNew = true;
            }
            g_sys->UnlockRect();
            g_outWake.notify_all();
        }
    }
    if (back) back->Release();
}

void ApplyPad() {
    Input in;
    {
        std::lock_guard lock(g_inLock);
        in = g_in;
    }
    uint32_t b = in.buttons;
    game::CControllerState s{};
    s.LeftStickX = Stick(in.lx), s.LeftStickY = Stick(in.ly), s.RightStickX = Stick(in.rx), s.RightStickY = Stick(in.ry);
    // the bits go in the order of CControllerState, as web/index.html has them
    int16_t* first = &s.LeftShoulder1;
    for (int i = 0; i < 16; ++i) first[i] = On(b, i);
    game::GetPad(0)->NewState = s;
    game::GetPad(1)->NewState = game::CControllerState{};
}

void ApplyMouse() {
    auto* now = (uint8_t*)0xB73418;       // CPad::NewMouseControllerState: lmb, rmb, ..., x at 0x0C, y at 0x10
    memcpy((void*)0xB7342C, now, 0x14);  // CPad::OldMouseControllerState
    memset(now, 0, 0x14);
    std::lock_guard lock(g_inLock);
    int32_t dx = (int32_t)((uint32_t)g_in.lookX - (uint32_t)g_takenX), dy = (int32_t)((uint32_t)g_in.lookY - (uint32_t)g_takenY);
    g_takenX = g_in.lookX, g_takenY = g_in.lookY;
    if (game::MenuActive()) return;
    now[0] = g_in.buttons >> 13 & 1;                              // fire
    now[1] = (g_in.buttons >> 2 | g_in.buttons >> 16) & 1;       // aim: on foot, a passenger's (R1), a driver's (bit 16)
    // the menu's inverted axes undone, as Patches.cpp does for our cursor: a finger to the right turns to the right
    game::Field<float>(now, 0x0C) = (float)dx / 10.0f * (game::Ref<uint8_t>(0xBA6744) ? -1.0f : 1.0f);
    game::Field<float>(now, 0x10) = (float)dy / 10.0f * (game::Ref<uint8_t>(0xBA6745) ? -1.0f : 1.0f);
}

void GiveFocusBack() {
    HWND own = (HWND)game::GameWindow();
    if (!own || GetForegroundWindow() != own) return;
    if (HWND pc = FindWindowW(nullptr, L"GTA San Andreas (PC)")) SetForegroundWindow(pc);
}

}  // namespace coop::phone

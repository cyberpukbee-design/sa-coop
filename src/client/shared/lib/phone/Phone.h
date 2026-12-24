#pragma once
// The phone's player: SA-PHONE.exe, on this PC, carries a copy's picture to a phone's browser and its touches back.
// [phone] port in the copy's ini is where it listens (127.0.0.1 only), role 1 is the copy the phone plays, 0 the PC's own,
// whose picture the phone sees during a new game's prologue.
//
// To SA-PHONE:   "SAH1" u32 role, 0, 0 once; then "SAS1" u32 flags, 0, 0 (state) or "SAV1" u32 flags, w, h and w*h*4 of BGRX
// From SA-PHONE: 28 bytes, "SAP1" u32 seq, u32 buttons, i16 lx ly rx ry, i32 lookX lookY, or "SAF1" u32 frames a second
#include <cstdint>

namespace coop::phone {

enum Flags : uint32_t { VEHICLE = 1, MENU = 2, PLAYING = 4, ONLINE = 8 };

void Start(int port, int role, int width, int height);
void Stop();                  // the game closes
bool Plays();                 // this copy is the phone's: the PC's keyboard, mouse and focus are not for it
void SetFlags(uint32_t f);
void SendPicture();           // the frame drawn so far, when it is wanted and due
void DropSurfaces();          // before the device's reset, which fails while they live
void ApplyPad();              // over CPad::UpdatePads' result
void ApplyMouse();            // in place of CPad::UpdateMouse
void GiveFocusBack();         // the PC's player keeps the keyboard

}  // namespace coop::phone

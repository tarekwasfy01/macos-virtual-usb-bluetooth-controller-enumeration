#ifndef VCOM_PROFILE_BRIDGE_H
#define VCOM_PROFILE_BRIDGE_H
#include <stddef.h>
#include <stdint.h>
int vcom_validate_usb_profile(const uint8_t *device, size_t deviceLength,
                              const uint8_t *configuration, size_t configurationLength,
                              uint32_t speed);
#endif

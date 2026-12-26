#include "../macos/AudioDriverKit/Prototype/SimpleAudioDriverExtension/PCMTransport.hpp"
#include <cassert>
#include <thread>
#include <vector>

int main() {
    PCMFrameRing ring;
    std::vector<int16_t> input(9000), output(9000);
    for (size_t i = 0; i < input.size(); ++i) input[i] = static_cast<int16_t>(i);
    assert(ring.read(output.data(), 1) == 0);
    assert(ring.write(input.data(), 9000) == 8192);
    assert(ring.write(input.data(), 1) == 0);
    assert(ring.read(output.data(), 4000) == 4000);
    for (size_t i = 0; i < 4000; ++i) assert(output[i] == input[i]);
    assert(ring.write(input.data(), 4000) == 4000);
    assert(ring.read(output.data(), 8192) == 8192);
    for (size_t i = 0; i < 4192; ++i) assert(output[i] == input[i + 4000]);
    for (size_t i = 0; i < 4000; ++i) assert(output[i + 4192] == input[i]);

    constexpr uint32_t total = 1000000;
    std::thread producer([&] {
        for (uint32_t i = 0; i < total;) {
            const int16_t value = static_cast<int16_t>(i % 30000);
            if (ring.write(&value, 1)) ++i;
            else std::this_thread::yield();
        }
    });
    for (uint32_t i = 0; i < total;) {
        int16_t value;
        if (ring.read(&value, 1)) {
            assert(value == static_cast<int16_t>(i % 30000));
            ++i;
        } else std::this_thread::yield();
    }
    producer.join();
}

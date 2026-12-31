// Minimal fcitx5 addon exposing a per-display Unix socket so maclaw-rdpd can
// call mostRecentInputContext()->commitString(utf8) without clipboard pollution
// or X11 keycode races.
#include <atomic>
#include <cstring>
#include <string>
#include <thread>
#include <unistd.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>

#include <fcitx-utils/eventdispatcher.h>
#include <fcitx/addonfactory.h>
#include <fcitx/addoninstance.h>
#include <fcitx/addonmanager.h>
#include <fcitx/inputcontext.h>
#include <fcitx/instance.h>

namespace {

class MaclawIMEAddon final : public fcitx::AddonInstance {
public:
    explicit MaclawIMEAddon(fcitx::Instance *instance) : instance_(instance) {
        dispatcher_.attach(&instance_->eventLoop());
        const char *envSock = std::getenv("MACLAW_IME_SOCK");
        sockPath_ = (envSock && envSock[0]) ? envSock : "/tmp/maclaw-ime.sock";
        running_.store(true);
        worker_ = std::thread([this]() { serve(); });
    }

    ~MaclawIMEAddon() override {
        running_.store(false);
        if (listenFD_ >= 0) {
            shutdown(listenFD_, SHUT_RDWR);
            close(listenFD_);
            listenFD_ = -1;
        }
        if (worker_.joinable()) {
            worker_.join();
        }
        dispatcher_.detach();
        unlink(sockPath_.c_str());
    }

private:
    void serve() {
        unlink(sockPath_.c_str());
        int fd = socket(AF_UNIX, SOCK_STREAM, 0);
        if (fd < 0) return;
        sockaddr_un addr{};
        addr.sun_family = AF_UNIX;
        std::strncpy(addr.sun_path, sockPath_.c_str(), sizeof(addr.sun_path) - 1);
        if (bind(fd, reinterpret_cast<sockaddr *>(&addr), sizeof(addr)) != 0) {
            close(fd);
            return;
        }
        chmod(sockPath_.c_str(), 0600);
        if (listen(fd, 8) != 0) {
            close(fd);
            return;
        }
        listenFD_ = fd;
        while (running_.load()) {
            int cfd = accept(fd, nullptr, nullptr);
            if (cfd < 0) {
                if (!running_.load()) break;
                continue;
            }
            std::string utf8;
            char buf[4096];
            ssize_t n;
            while ((n = read(cfd, buf, sizeof(buf))) > 0) {
                utf8.append(buf, static_cast<size_t>(n));
                if (utf8.size() > 65536) break;
            }
            close(cfd);
            if (!utf8.empty() && instance_) {
                dispatcher_.schedule([this, text = std::move(utf8)]() {
                    if (auto *ic = instance_->mostRecentInputContext()) {
                        ic->commitString(text);
                    }
                });
            }
        }
    }

    fcitx::Instance *instance_;
    fcitx::EventDispatcher dispatcher_;
    std::string sockPath_;
    std::atomic<bool> running_{false};
    int listenFD_{-1};
    std::thread worker_;
};

class MaclawIMEFactory final : public fcitx::AddonFactory {
public:
    fcitx::AddonInstance *create(fcitx::AddonManager *manager) override {
        return new MaclawIMEAddon(manager->instance());
    }
};

} // namespace

FCITX_ADDON_FACTORY(MaclawIMEFactory)

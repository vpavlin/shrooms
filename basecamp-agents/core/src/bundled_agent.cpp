#include "bundled_agent.h"
#include "shrooms_agents.h"

#include <atomic>
#include <cerrno>
#include <chrono>
#include <condition_variable>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <mutex>
#include <signal.h>
#ifdef __linux__
#include <sys/prctl.h>
#endif
#include <sys/stat.h>
#include <sys/types.h>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>
#include <vector>

#include "shrooms_agent_blob.h"

namespace agents {

namespace {

// One path for every version, replaced in place when the content differs.
// Not a name per content: a cage mounts the agent's binary by its path (its
// way to its model, ADR-059), so a cage made by one version could not run the
// next one's, and every update broke every cage ("executable file not found",
// 2026-12-16). An installed agent keeps one path for the same reason.
bool sameContent(const std::string& path)
{
    struct stat st{};
    if (::stat(path.c_str(), &st) != 0 || static_cast<std::uint64_t>(st.st_size) != shrooms_agent_bin_len) return false;
    int fd = ::open(path.c_str(), O_RDONLY | O_CLOEXEC);
    if (fd < 0) return false;
    std::vector<unsigned char> buf(1 << 16);
    std::uint64_t at = 0;
    bool same = true;
    while (same && at < shrooms_agent_bin_len) {
        ssize_t n = ::read(fd, buf.data(), buf.size());
        if (n <= 0) { same = false; break; }
        same = std::memcmp(buf.data(), shrooms_agent_bin + at, static_cast<size_t>(n)) == 0;
        at += static_cast<std::uint64_t>(n);
    }
    ::close(fd);
    return same && at == shrooms_agent_bin_len;
}

std::string home()
{
    const char* h = std::getenv("HOME");
    return h ? h : "";
}

std::string baseDir() { return home() + "/.local/share/shrooms-agents"; }

// Writes the binary out unless it is there already, whole. Through a
// temporary file and a rename: a core started twice at once must not run a
// half-written agent.
bool writeOut(const std::string& path, std::string& err)
{
    if (sameContent(path)) return true;
    if (!makeDirs(baseDir() + "/bin", 0700)) { err = "cannot make " + baseDir() + "/bin"; return false; }
    const std::string tmp = path + ".tmp." + std::to_string(::getpid());
    int fd = ::open(tmp.c_str(), O_WRONLY | O_CREAT | O_TRUNC | O_CLOEXEC, 0700);
    if (fd < 0) { err = std::string("writing the agent: ") + std::strerror(errno); return false; }
    std::uint64_t done = 0;
    while (done < shrooms_agent_bin_len) {
        ssize_t n = ::write(fd, shrooms_agent_bin + done, shrooms_agent_bin_len - done);
        if (n <= 0) { ::close(fd); ::unlink(tmp.c_str()); err = std::string("writing the agent: ") + std::strerror(errno); return false; }
        done += static_cast<std::uint64_t>(n);
    }
    ::close(fd);
    if (::rename(tmp.c_str(), path.c_str()) != 0) { ::unlink(tmp.c_str()); err = std::string("placing the agent: ") + std::strerror(errno); return false; }
    return true;
}

// An agent answers on this user's socket: the one installed, or ours.
bool agentAnswers()
{
    std::string out, err;
    return request(kLocal, "GET", "/v1/meshes", "", 3, out, err);
}

}  // namespace

struct State {
    std::mutex mu;
    std::condition_variable cv;
    bool stopping = false;
    std::thread watcher;
    pid_t child = -1;
    std::string state = "starting";
};

static State& st()
{
    static State s;
    return s;
}

BundledAgent& bundledAgent()
{
    static BundledAgent a;
    return a;
}

std::string BundledAgent::state()
{
    std::lock_guard<std::mutex> lk(st().mu);
    return st().state;
}

void BundledAgent::start()
{
    State& s = st();
    std::lock_guard<std::mutex> lk(s.mu);
    if (s.watcher.joinable()) return;
    if (shrooms_agent_bin_len == 0) { s.state = "none"; return; }
    s.stopping = false;
    // Forked from this thread, which lives as long as the watching: the
    // child is told to end when its parent THREAD does (PR_SET_PDEATHSIG),
    // not its process, so a short-lived thread would take it down at once.
    s.watcher = std::thread([&s] {
        const std::string bin = baseDir() + "/bin/shrooms-agent";
        const std::string log = baseDir() + "/agent.log";
        while (true) {
            {
                std::unique_lock<std::mutex> lk(s.mu);
                if (s.stopping) return;
                if (s.child > 0) {
                    int status = 0;
                    if (::waitpid(s.child, &status, WNOHANG) == s.child) s.child = -1;
                }
            }
            bool mine;
            { std::lock_guard<std::mutex> lk(s.mu); mine = s.child > 0; }
            if (!mine) {
                if (agentAnswers()) {
                    std::lock_guard<std::mutex> lk(s.mu);
                    s.state = "external";
                } else {
                    std::string err;
                    if (!writeOut(bin, err)) {
                        std::lock_guard<std::mutex> lk(s.mu);
                        s.state = err;
                    } else {
                        ChildEnv env = childEnv();
                        std::vector<char*> argv = {const_cast<char*>(bin.c_str()), nullptr};
                        pid_t pid = ::fork();
                        if (pid == 0) {
#ifdef __linux__
                            ::prctl(PR_SET_PDEATHSIG, SIGTERM);
#endif
                            // macOS has no parent-death signal: an agent left
                            // by a Basecamp killed outright keeps running, and
                            // the next start finds it answering and uses it
                            // ("external") rather than starting a second one.
                            int fd = ::open(log.c_str(), O_WRONLY | O_CREAT | O_APPEND, 0600);
                            if (fd >= 0) { ::dup2(fd, 1); ::dup2(fd, 2); }
                            int nul = ::open("/dev/null", O_RDONLY);
                            if (nul >= 0) ::dup2(nul, 0);
                            for (int f = 3; f < 1024; f++) ::close(f);
                            ::execve(argv[0], argv.data(), env.ptrs.data());
                            ::_exit(127);
                        }
                        std::lock_guard<std::mutex> lk(s.mu);
                        if (pid > 0) { s.child = pid; s.state = "running"; }
                        else s.state = std::string("starting the agent: ") + std::strerror(errno);
                    }
                }
            }
            std::unique_lock<std::mutex> lk(s.mu);
            s.cv.wait_for(lk, std::chrono::seconds(15), [&s] { return s.stopping; });
            if (s.stopping) return;
        }
    });
}

void BundledAgent::stop()
{
    State& s = st();
    std::thread t;
    {
        std::lock_guard<std::mutex> lk(s.mu);
        s.stopping = true;
        if (s.child > 0) ::kill(s.child, SIGTERM);
        t.swap(s.watcher);
    }
    s.cv.notify_all();
    if (t.joinable()) t.join();
    std::lock_guard<std::mutex> lk(s.mu);
    if (s.child > 0) {
        ::waitpid(s.child, nullptr, 0);
        s.child = -1;
    }
}

}  // namespace agents

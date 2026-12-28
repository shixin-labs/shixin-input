// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "policy.h"
namespace shixin {
// All calls are on the TSF apartment. The transport is a bounded SPSC queue;
// Host never opens pipes, allocates, or waits except in wait_until.
struct Host {
  virtual ~Host() = default;
  virtual bool send(uint32_t ctx, uint32_t seq, uint32_t sym, uint32_t mods,
                    uint8_t flags) = 0;
  virtual void pump() = 0;
  virtual uint64_t now() = 0; // monotonic nanoseconds
  virtual void wait_until(uint64_t deadline) = 0;
  virtual void degraded() = 0;
};
// context_id is the engine context for a focus epoch. The engine keeps a
// Rime session per context until the connection closes, so a new id per
// focus would leak one session per focus change in long-running apps.
// Alternating two ids bounds that to two, while replies to the previous
// focus still carry the other id and are dropped (Core::result).
inline uint32_t context_id(uint32_t epoch) { return 1 + (epoch & 1); }
struct Completion {
  bool accept = false, notify = false;
  uint32_t repair = 0;
};
struct Core {
  static constexpr uint64_t kBudget = 8000000;
  std::array<Policy, 256> policies{};
  Policy::Tables tables;
  std::array<bool, 256> installed{};
  struct Pending {
    uint32_t seq = 0, sym = 0;
    bool notify = false, eaten = false;
  };
  std::array<Pending, 128> pending{};
  uint32_t ctx = 0, sent = 0, received = 0, applied = 0;
  uint64_t cycle = 0;
  uint16_t policy = 0;
  bool connected = false, secure = true, known = false, migrating = false;
  uint32_t answer_seq = 0;
  bool answer_handled = false;
  static constexpr uint64_t kMentionIdle = 30000000000ULL;
  bool mention = false;
  uint32_t mention_len = 0;
  uint64_t mention_at = 0;
  void clear_mention() {
    mention = false;
    mention_len = 0;
    mention_at = 0;
  }
  static bool is_mention_key(uint32_t sym) {
    return (sym >= 'a' && sym <= 'z') || (sym >= 'A' && sym <= 'Z') ||
           (sym >= '0' && sym <= '9') || sym == '.' || sym == '_' ||
           sym == '-' || sym == '+' || sym == '@';
  }
  bool idle_chinese(const Policy &p) const {
    auto a = Disposition(p.printable['a' - 0x20] & 3);
    auto at = Disposition(p.printable['@' - 0x20] & 3);
    return a == Eat && (at == Pass || at == Notify);
  }
  void reset() {
    ++cycle;
    migrating = false;
    connected = false;
    known = false;
    clear_mention();
    installed.fill(false);
    tables.clear();
    sent = received = applied = 0;
    answer_seq = 0;
  }
  void focus(uint32_t id, bool password) {
    ctx = id;
    secure = password;
    known = false;
    clear_mention();
    received = applied = sent;
  }
  bool install(std::string_view b) {
    // Decode into the free part of the tables; a malformed frame must not
    // corrupt a policy still in use, and claims nothing until it is kept.
    Policy p;
    if (!p.decode(b, tables) || p.id >= policies.size() ||
        p.composing >= policies.size())
      return false;
    p.commit(tables);
    policies[p.id] = p;
    installed[p.id] = true;
    return true;
  }
  Completion result(const Result &r) {
    if (!connected || secure || r.ctx != ctx || r.seq > sent ||
        (r.seq && r.seq <= received) || r.policy >= installed.size() ||
        !installed[r.policy])
      return {};
    if (r.seq && pending[r.seq % pending.size()].seq != r.seq)
      return {};
    // Intermediate replies carry commits, but cannot replace the policy
    // predicted for later keys that are already in flight.
    if (r.seq == sent || (!r.seq && received == sent)) {
      policy = r.policy;
      known = true;
    }
    if ((r.flags & (kASCII | kComposing)) || !r.commit.empty())
      clear_mention();
    if (r.seq)
      received = r.seq;
    Completion out;
    out.accept = true;
    if (r.seq) {
      auto p = pending[r.seq % pending.size()];
      if (p.seq != r.seq)
        return {};
      out.notify = p.notify;
      if (p.eaten && !(r.flags & kHandled) && p.sym >= 0x20 && p.sym <= 0x7e)
        out.repair = p.sym;
      answer_seq = r.seq;
      answer_handled = (r.flags & kHandled) != 0;
    }
    return out;
  }
  void acknowledge(uint32_t seq) {
    if (seq > applied && seq <= received)
      applied = seq;
  }
  // Recover only eaten printable keys whose replies never arrived. Notify
  // and ASK keys already passed to the application; accepted replies are
  // drained by the apartment before this literal tail is inserted.
  size_t fallback(char *out, size_t capacity) const {
    if (secure)
      return 0;
    size_t n = 0;
    for (uint32_t i = 0; i < sent - received && i < pending.size(); ++i) {
      const auto seq = received + 1 + i;
      const auto &p = pending[seq % pending.size()];
      if (p.seq == seq && p.eaten && !p.notify && p.sym >= 0x20 &&
          p.sym <= 0x7e && n < capacity)
        out[n++] = char(p.sym);
    }
    return n;
  }
  bool fail(Host &h) {
    connected = false;
    known = false;
    clear_mention();
    h.degraded();
    return false;
  }
  // barrier waits until results for every sent key have arrived (and, with
  // text, been applied), up to deadline. A timeout passes only the current
  // key through, as on macOS: the connection stays, and late results are
  // applied when they arrive. A slow result (智能排序 holds one for up to
  // 16 ms) must not drop the connection and end the composition.
  bool barrier(Host &h, uint64_t deadline, bool text) {
    auto context = ctx;
    auto connection = cycle;
    while (connected && (received < sent || (text && applied < sent))) {
      if (h.now() >= deadline)
        return timeout();
      h.pump();
      if (ctx != context || cycle != connection || secure || migrating)
        return false;
      if (received >= sent && (!text || applied >= sent))
        return true;
      if (h.now() >= deadline)
        return timeout();
      h.wait_until(deadline);
    }
    return connected;
  }
  // await_known waits, within the key's budget, for the policy to become
  // known: after a focus change it comes in the focus reply, which has no
  // sequence number, so barrier alone would return at once and the first
  // key typed into a new field would pass through raw.
  bool await_known(Host &h, uint64_t deadline) {
    auto context = ctx;
    auto connection = cycle;
    if (!barrier(h, deadline, false))
      return false;
    while (connected && !known) {
      if (h.now() >= deadline)
        return timeout();
      h.pump();
      if (ctx != context || cycle != connection || secure || migrating)
        return false;
      if (known)
        return true;
      if (h.now() >= deadline)
        return timeout();
      h.wait_until(deadline);
    }
    return known;
  }
  uint32_t timeouts = 0;
  bool timeout() {
    ++timeouts;
    return false;
  }
  bool key(uint32_t sym, uint32_t mods, Host &h) {
    if (secure || !connected || migrating)
      return false;
    uint64_t now_ns = h.now();
    uint64_t deadline = now_ns + kBudget;
    bool modifier = sym >= 0xffe1 && sym <= 0xffe4;
    if (mention && !(mods & kRelease) && now_ns - mention_at > kMentionIdle)
      clear_mention();
    if (!known && !await_known(h, deadline)) {
      if (mention && !modifier && !(mods & kRelease)) {
        if (!(mods & kCommand) && is_mention_key(sym)) {
          ++mention_len;
          mention_at = now_ns;
        } else if (!(mods & (kCommand | kShift)) && sym == 0xff08 &&
                   mention_len > 0) {
          --mention_len;
          mention_at = now_ns;
        } else {
          clear_mention();
        }
      }
      return false;
    }
    auto a = policies[policy].lookup(tables, sym, mods);
    auto disposition = Disposition(a & 3);
    auto apply_mention = [&](bool update) {
      if (!mention || modifier || (mods & kRelease))
        return;
      const auto &p = policies[policy];
      if ((mods & kCommand) || !idle_chinese(p)) {
        if (update)
          clear_mention();
        return;
      }
      if (sym == 0xff08) {
        if (update) {
          if (!(mods & kShift) && mention_len > 0) {
            --mention_len;
            mention_at = now_ns;
          } else {
            clear_mention();
          }
        }
        return;
      }
      if (is_mention_key(sym)) {
        if (update) {
          ++mention_len;
          mention_at = now_ns;
        }
        if (disposition == Eat)
          disposition =
              Disposition(p.command_default & 3) == Notify ? Notify : Pass;
        return;
      }
      if (update)
        clear_mention();
    };
    apply_mention(false);
    if (disposition == Pass || disposition == Notify) {
      if (!modifier && sent > applied) {
        if (!barrier(h, deadline, true))
          return false;
        a = policies[policy].lookup(tables, sym, mods);
        disposition = Disposition(a & 3);
      }
    }
    if (mention) {
      apply_mention(true);
    } else if (sym == '@' && !(mods & (kCommand | kRelease)) &&
               (disposition == Pass || disposition == Notify) &&
               idle_chinese(policies[policy])) {
      mention = true;
      mention_len = 0;
      mention_at = now_ns;
    }
    if (disposition == Pass || disposition == Notify) {
      if (disposition == Pass &&
          !((mods & kShift && policies[policy].notify & 1) ||
            (mods & kControl && policies[policy].notify & 2)))
        return false;
      // Passed shortcuts while Shift is held cancel Rime's Shift tap.
      if (!modifier && (mods & kRelease))
        return false;
      disposition = Notify;
    }
    if (disposition == Ask && !barrier(h, deadline, true))
      return false;
    if (disposition == Eat && ((a >> 2) & 3) == 1 &&
        !installed[policies[policy].composing])
      return fail(h);
    if (sent - applied >= pending.size() - 1 || sent == UINT32_MAX)
      return fail(h);
    auto seq = sent + 1;
    auto flags = uint8_t(disposition == Ask      ? 1
                         : disposition == Notify ? 2
                                                 : 0);
    if (!h.send(ctx, seq, sym, mods, flags))
      return fail(h);
    sent = seq;
    pending[seq % pending.size()] = {seq, sym, disposition == Notify,
                                     disposition == Eat};
    if (disposition == Notify) {
      known = false;
      return false;
    }
    if (disposition == Ask) {
      if (!barrier(h, deadline, false) || answer_seq != seq)
        return false;
      return answer_handled;
    }
    switch ((a >> 2) & 3) {
    case 1:
      if (!installed[policies[policy].composing])
        return fail(h);
      policy = policies[policy].composing;
      break;
    case 2:
      known = false;
      break;
    default:
      break;
    }
    return true;
  }
};
} // namespace shixin

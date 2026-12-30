import React from 'react';
import clsx from 'clsx';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import Layout from '@theme/Layout';
import Link from '@docusaurus/Link';
import Translate from '@docusaurus/Translate';
import styles from './index.module.css';

const REPO_URL = 'https://github.com/wenyinos/picoclaw';

const stats = [
  {
    value: '1.4.1',
    labelId: 'homepage.stat.version',
    label: 'Current stable',
  },
  {
    value: 'v4',
    labelId: 'homepage.stat.schema',
    label: 'Memory schema',
  },
  {
    value: '6',
    labelId: 'homepage.stat.layers',
    label: 'Memory layers',
  },
  {
    value: '20+',
    labelId: 'homepage.stat.channels',
    label: 'Channel types',
  },
];

const releaseHighlights = [
  {
    number: '01',
    titleId: 'release.backup-verified.title',
    title: 'Standalone RAG Knowledge Base',
    bodyId: 'release.backup-verified.body',
    body: 'Isolated SQLite knowledge base at <workspace>/knowledge/rag.db with managed source docs, read-only knowledge_search (private/group switches, shared-only in groups), delete guards, picoclaw knowledge CLI and a dedicated /knowledge dashboard with settings.',
  },
  {
    number: '02',
    titleId: 'release.full-migration.title',
    title: 'Encrypted & Remote Backups',
    bodyId: 'release.full-migration.body',
    body: 'Top-level backup config adds argon2id streaming .tar.gz.enc encryption and WebDAV/S3 remote sync with scoped retention pruning. Credentials stay in .security.yml, sync_full requires encryption, and full-backup notices dynamically reflect encryption status.',
  },
  {
    number: '03',
    titleId: 'release.restore-safety.title',
    title: 'Evolution Runs & Safe Rollback',
    bodyId: 'release.restore-safety.body',
    body: 'Trigger manual single cold-path Evolution runs with reports, auto-snapshot applied skills, preview diffs with drift detection (forced rollback option) and create pre-rollback backups via CLI, /api/evolution/* or the /config Evolution panel.',
  },
  {
    number: '04',
    titleId: 'release.backup-policy.title',
    title: 'Sensitivity, Replies & Shutdown',
    bodyId: 'release.backup-policy.body',
    body: 'memory.sensitivity_capture (default explicit_only) routes non-secret sensitive candidates to review while rejecting secrets; OneBot, Matrix, Slack and DingTalk gain reply references (11 channels total); graceful shutdown now drains tracked workers safely.',
  },
];

const memoryGuarantees = [
  {
    icon: '🗂️',
    titleId: 'memory.domains.title',
    title: 'Domains and routing',
    bodyId: 'memory.domains.body',
    body: 'Every entry carries a domain_id; dedupe, near-duplicate merge, scalar replacement, capsules and personas never cross domains. domain_routes maps a channel or channel+chat to a domain, per-domain personas fall back to the global default, and uncategorized rows stay in legacy_unassigned.',
  },
  {
    icon: '🔐',
    titleId: 'memory.ledger.title',
    title: 'Independent forget ledger',
    bodyId: 'memory.ledger.body',
    body: 'Forget writes a versioned HMAC selector and target manifest to forget-ledger.db before the main database changes. The ledger stores no text, fails closed on missing or damaged identity, supports HMAC key rotation (ledger_keys), syncs source retractions across backups, and pairs both databases in verified backups.',
  },
  {
    icon: '🧾',
    titleId: 'memory.receipts.title',
    title: 'Per-backend receipts and leases',
    bodyId: 'memory.receipts.body',
    body: 'JSONL, Seahorse and Evolution cleanup record removed, verified_absent, unavailable or outcome_unknown per locator. Lease fencing stops stale workers, a missing receipt or removed=0 is never completion, and an interrupted run cannot be promoted to verified_absent.',
  },
  {
    icon: '🛡️',
    titleId: 'memory.egress.title',
    title: 'Send-point egress gate',
    bodyId: 'memory.egress.body',
    body: 'With allowed_chat_recipients set, every actual provider call must match: primary, fallback, retry, streaming, /btw, subagents and summaries. Optional summary_enabled and allow_tool_forwarding guards keep private memory out of external tools; denials are non-retryable.',
  },
  {
    icon: '🚦',
    titleId: 'memory.recovery.title',
    title: 'Fail-closed recovery gate',
    bodyId: 'memory.recovery.body',
    body: 'Pending or blocked intents, unresolved cleanup or an unverified applied obligation make long-term memory unavailable instead of serving stale state. Ordinary chat continues without memory, and the upgrade wizard remains an explicit owner action followed by a restart recheck.',
  },
  {
    icon: '🔎',
    titleId: 'memory.visibility.title',
    title: 'Hybrid retrieval, visibility first',
    bodyId: 'memory.visibility.body',
    body: 'Anchor, FTS5, LIKE, temporal, one-hop and optional chunked semantic channels share dedup and MMR; evidence floors return empty when no answer exists. Status, domain, realm, audience and TTL filters run in SQL before LIMIT; group and public chats only see realm=real and never private memory.',
  },
];

const features = [
  {
    icon: '🪶',
    titleId: 'feature.binary.title',
    title: 'Single Go binary',
    bodyId: 'feature.binary.body',
    body: 'Runs on x86_64, ARM64, ARMv7, RISC-V and LoongArch on Linux, macOS, Windows, Android/Termux and Docker with no external database. Config schema v3 keeps secrets in .security.yml, and older config files migrate automatically on load.',
  },
  {
    icon: '💬',
    titleId: 'feature.channels.title',
    title: 'Chat apps you already use',
    bodyId: 'feature.channels.body',
    body: 'Telegram, Discord, Slack, Feishu, WeCom and WeCom App, WeChat, QQ, DingTalk, LINE, IRC, MQTT, VK, DeltaChat, WhatsApp and WhatsApp Native, OneBot, Matrix (E2EE), Email, iMessage, MaixCam, Teams/Slack webhooks and native Pico WebSocket — with DM pairing, group triggers and auto-reply, group history, quoted replies, native approvals (including Telegram ephemeral group prompts), and five-language bot menus.',
  },
  {
    icon: '🔌',
    titleId: 'feature.providers.title',
    title: 'Providers and model routing',
    bodyId: 'feature.providers.body',
    body: 'OpenAI-compatible APIs, native Anthropic Messages, Gemini, Bedrock, Azure and local runtimes (Ollama, LM Studio, VLLM, LiteLLM), with fallback chains, persisted streaming cooldowns, a light model for side questions, multi-agent dispatch rules and optional intent routing weights.',
  },
  {
    icon: '🧰',
    titleId: 'feature.tools.title',
    title: 'Tools and automation',
    bodyId: 'feature.tools.body',
    body: 'Workspace files, OOXML reader, guarded shell and programs with optional bwrap isolation, web search and fetch plus Zhihu and DeepSeek search, image search and generation (including OpenAI-compatible single-reference editing), TTS/ASR, media delivery, MCP servers, skills, cron, heartbeat, hooks, async subagents, todo and approvals — with per-tool private/group switches.',
  },
  {
    icon: '📦',
    titleId: 'feature.portable.title',
    title: 'Portable workspace and backups',
    bodyId: 'feature.portable.body',
    body: 'The workspace holds no machine-specific absolute paths. Stop the process, keep memory.db and forget-ledger.db together, and move it to another machine. Verified memory and full-installation archives use VACUUM INTO snapshots, queued restores, rollback copies and post-restore health checks.',
  },
  {
    icon: '📊',
    titleId: 'feature.dashboard.title',
    title: 'Companion dashboard',
    bodyId: 'feature.dashboard.body',
    body: 'The launcher offers password login with CSRF protection, /memory (overview, search, review, timeline, relationship, personas, governance, settings, database maintenance and upgrade wizard), plus channels, models, multi-agent routing, tools, cron, voice and log pages, secure Pico WebSocket chat and native approval cards.',
  },
];

function Stat({ value, label, labelId }) {
  return (
    <div className={styles.statItem}>
      <span className={styles.statValue}>{value}</span>
      <span className={styles.statLabel}>
        <Translate id={labelId}>{label}</Translate>
      </span>
    </div>
  );
}

function HighlightCard({ number, title, body, titleId, bodyId }) {
  return (
    <article className={styles.highlightCard}>
      <span className={styles.cardNumber}>{number}</span>
      <h3>
        <Translate id={titleId}>{title}</Translate>
      </h3>
      <p>
        <Translate id={bodyId}>{body}</Translate>
      </p>
    </article>
  );
}

function GuaranteeCard({ icon, title, body, titleId, bodyId }) {
  return (
    <article className={styles.guaranteeCard}>
      <div className={styles.cardIcon} aria-hidden="true">
        {icon}
      </div>
      <h3>
        <Translate id={titleId}>{title}</Translate>
      </h3>
      <p>
        <Translate id={bodyId}>{body}</Translate>
      </p>
    </article>
  );
}

function Home() {
  const { siteConfig } = useDocusaurusContext();
  return (
    <Layout
      title={siteConfig.title}
      description="PicoClaw 1.4.1: unified remote backup encryption and private-network HTTP restrictions, 3-state /knowledge FTS status, and full production wiring of memory_actor_bindings and memory_processing_grants."
    >
      <header className={clsx('hero hero--primary', styles.heroBanner)}>
        <div className="container">
          <p className={styles.versionBadge}>
            <span className={styles.versionDot} aria-hidden="true" />
            <Translate id="homepage.badge">v1.4.1 · Current stable</Translate>
          </p>
          <h1 className={styles.heroTitle}>
            <Translate id="homepage.title">PicoClaw</Translate>
          </h1>
          <p className={styles.heroSubtitle}>
            <Translate id="homepage.subtitle">
              A personal AI assistant that remembers — governed SQLite memory,
              a portable workspace, and one self-hosted Go binary.
            </Translate>
          </p>
          <div className={styles.statsBar}>
            {stats.map((item) => (
              <Stat key={item.labelId} {...item} />
            ))}
          </div>
          <div className={styles.buttons}>
            <Link
              className="button button--secondary button--lg"
              to="/docs/getting-started"
            >
              <Translate id="homepage.getStarted">Get started</Translate>
            </Link>
            <Link
              className="button button--outline button--secondary button--lg"
              to="/docs/memory"
            >
              <Translate id="homepage.memory">Long-term memory</Translate>
            </Link>
            <Link
              className="button button--outline button--secondary button--lg"
              to={REPO_URL}
            >
              GitHub
            </Link>
          </div>
        </div>
      </header>

      <main>
        <section className={styles.releaseSection}>
          <div className="container">
            <div className={styles.sectionHeader}>
              <span className={styles.sectionKicker}>
                <Translate id="release.kicker">Release focus</Translate>
              </span>
              <h2>
                <Translate id="release.title">New in 1.4.1</Translate>
              </h2>
              <p>
                <Translate id="release.subtitle">
                  1.4.1 enforces encryption across both sync_memory and sync_full remote backups (private-network HTTP only),
                  refines /knowledge FTS tokenizer status to three states, and wires memory_actor_bindings and
                  memory_processing_grants across runtime send points, REST API, CLI and dashboard UI (zero schema change, opt-in default off).
                </Translate>
              </p>
            </div>
            <div className={styles.highlightGrid}>
              {releaseHighlights.map((item) => (
                <HighlightCard key={item.number} {...item} />
              ))}
            </div>
          </div>
        </section>

        <section className={styles.memorySection}>
          <div className="container">
            <div className={styles.sectionHeader}>
              <span className={styles.sectionKicker}>
                <Translate id="memory.kicker">Long-term memory</Translate>
              </span>
              <h2>
                <Translate id="memory.title">
                  Memory that is governed, not guessed
                </Translate>
              </h2>
              <p>
                <Translate id="memory.subtitle">
                  Schema v4 keeps long-term facts in SQLite as the only runtime source:
                  domain isolation, review and versioned corrections, an independent
                  forget ledger, fail-closed recovery, hybrid/semantic retrieval and
                  explicit egress control.
                </Translate>
              </p>
            </div>
            <div className={styles.guaranteeGrid}>
              {memoryGuarantees.map((item) => (
                <GuaranteeCard key={item.titleId} {...item} />
              ))}
            </div>
            <div className={styles.memoryLinks}>
              <Link className="button button--primary button--md" to="/docs/memory">
                <Translate id="memory.cta.guide">Read the memory guide</Translate>
              </Link>
              <Link
                className="button button--outline button--primary button--md"
                to="/docs/memory-schema-v4"
              >
                <Translate id="memory.cta.schema">Schema v4 and migration</Translate>
              </Link>
            </div>
          </div>
        </section>

        <section className={styles.featuresSection}>
          <div className="container">
            <div className={styles.sectionHeader}>
              <h2>
                <Translate id="feature.title">Everything else you need</Translate>
              </h2>
            </div>
            <div className={styles.featureGrid}>
              {features.map((item) => (
                <GuaranteeCard key={item.titleId} {...item} />
              ))}
            </div>
          </div>
        </section>

        <section className={styles.quickStartSection}>
          <div className="container">
            <div className={styles.quickStartGrid}>
              <div>
                <span className={styles.sectionKicker}>
                  <Translate id="quickstart.kicker">Two commands</Translate>
                </span>
                <h2>
                  <Translate id="quickstart.title">Run it locally</Translate>
                </h2>
                <p>
                  <Translate id="quickstart.body">
                    Create a workspace, then start the gateway. The optional
                    desktop launcher adds the Web UI and the /memory dashboard.
                  </Translate>
                </p>
                <Link
                  className="button button--primary button--lg"
                  to="/docs/getting-started"
                >
                  <Translate id="quickstart.cta">Installation guide</Translate>
                </Link>
              </div>
              <pre className={styles.codeBlock}>
                <code>{`picoclaw onboard
picoclaw gateway

# optional desktop UI
picoclaw-launcher`}</code>
              </pre>
            </div>
          </div>
        </section>

        <section className={styles.community}>
          <div className="container">
            <h2>
              <Translate id="community.title">Project links</Translate>
            </h2>
            <p className={styles.communityText}>
              <Translate id="community.body">
                This documentation site follows the wenyinos/picoclaw fork and
                the 1.4.1 release. The upstream project is sipeed/picoclaw.
              </Translate>
            </p>
            <div className={styles.communityLinks}>
              <Link className="button button--outline button--primary button--md" to={REPO_URL}>
                GitHub
              </Link>
              <Link
                className="button button--outline button--primary button--md"
                to={`${REPO_URL}/issues`}
              >
                <Translate id="community.issues">Issues</Translate>
              </Link>
              <Link
                className="button button--outline button--primary button--md"
                to={`${REPO_URL}/releases`}
              >
                <Translate id="community.releases">Releases</Translate>
              </Link>
              <Link
                className="button button--outline button--primary button--md"
                to="https://github.com/sipeed/picoclaw"
              >
                <Translate id="community.upstream">Upstream project</Translate>
              </Link>
            </div>
          </div>
        </section>
      </main>
    </Layout>
  );
}

export default Home;

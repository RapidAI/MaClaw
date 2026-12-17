// Prebuild guard for CSS/inline-style discipline baselines.
// - !important occurrences in assembled src/App.css must not exceed the
//   baseline (1560 as of the Phase B triage). They are concentrated in the
//   mc-* chat chrome (706 rules), where they override injected/duplicated
//   content; remove them only together with the Phase C inline-style
//   migration, after per-rule specificity checks.
// - TSX inline style attributes (style={{ ... }}) must not exceed the
//   baseline (4064 as of the Phase C inventory). Migrations to classes only
//   decrease this number.
// - CSS comments must stay balanced AND inert. Comments do not nest: one
//   stray unclosed `/*` comments out every rule up to the NEXT `*/`
//   silently (2026-12-10: `} /*` after the session-goal pill rule ate the
//   whole .caps-process-row base rule, and the coding trail's 思考过程
//   rows collapsed into the UA `summary { display: list-item }` layout).
//   The rules the browser actually keeps come from the comment-stripped
//   sheet, so that is the sheet this check reads.
// Refresh a baseline intentionally (after review) by editing the constants.

import {readdirSync, readFileSync} from 'node:fs'
import {join, resolve} from 'node:path'
import {fileURLToPath} from 'node:url'

const root = resolve(fileURLToPath(new URL('.', import.meta.url)), '..')

// Markers are assembled from pieces so this source cannot terminate its own
// comment scope by accident (a stray close inside a string literal is
// inert, but a stray open in source text is not).
const COMMENT_OPEN = '/' + '*'
const COMMENT_CLOSE = '*' + '/'

// Walk a stylesheet the way the browser walks it: a comment runs from the
// opening marker to the next closing marker — or to EOF when that never
// comes (comments do not nest). Returns the sheet the browser keeps plus
// every comment span with its offset, and reports an unterminated opening
// as a hard error.
function splitComments(css, name) {
    const issues = []
    const spans = []
    let active = ''
    let i = 0
    while (i < css.length) {
        const open = css.indexOf(COMMENT_OPEN, i)
        if (open === -1) {
            active += css.slice(i)
            break
        }
        active += css.slice(i, open)
        const close = css.indexOf(COMMENT_CLOSE, open + COMMENT_OPEN.length)
        const line = css.slice(0, open).split('\n').length
        if (close === -1) {
            issues.push(`${name}: CSS comment near line ${line} never closes — every rule after it is commented out`)
            // The unterminated span is reported once; its quoted rules are
            // not scanned separately, or one stray open would flood the
            // output with per-rule echoes of the same root cause.
            spans.push({text: css.slice(open + COMMENT_OPEN.length), line, unterminated: true})
            break
        }
        spans.push({text: css.slice(open + COMMENT_OPEN.length, close), line})
        i = close + COMMENT_CLOSE.length
    }
    return {active, spans, issues}
}

// True when the exact selector still opens a rule in the active sheet.
function selectorSurvives(selector, activeSheet) {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/\s+/g, '\\s*')
    // Anchored to a rule boundary so a longer selector that merely contains
    // the text (.caps-process-row:hover, summary.caps-process-row) does not
    // vouch for the bare one; a grouped member is allowed on either side.
    return new RegExp('(^|[}\\n])\\s*(?:[^{};\\n]*,\\s*)?' + escaped + '\\s*(,|\\{)').test(activeSheet)
}

// A declaration list with a statement separator — the shape of a real rule,
// not of a documentation quote like a bare `{ color: inherit }`. The
// selector has to look like a class/id so bare-glob glosses never trip the
// survivor check.
// Known miss, accepted on purpose: a swallowed one-declaration rule without
// a trailing semicolon (`… { flex: 1 }`) is not flagged. The separator is
// what tells rules apart from prose — prose that quotes a single
// declaration is common, and demanding it too would false-positive on
// future comment wording. Layout rules in this sheet carry several
// declarations, so the shapes that matter are covered.
const RULE_IN_COMMENT = new RegExp('(?:^|[^\\w-])([.#][\\w][^{}]*?)\\{([^{}]*;[^{}]*)\\}', 'g')

// Reports comments that disable rules: an unclosed opening kills everything
// to EOF; a closed span can eat the rules up to a later closing marker, and
// any rule shape inside it whose exact selector no longer opens a rule in
// the active sheet is flagged. Documentation quotes of REAL rules keep
// passing, because their selector is still there.
function commentSwallowIssues(css, name) {
    const {active, spans, issues} = splitComments(css, name)
    for (const span of spans) {
        if (span.unterminated) continue
        RULE_IN_COMMENT.lastIndex = 0
        let match
        while ((match = RULE_IN_COMMENT.exec(span.text)) !== null) {
            const selector = match[1].trim()
            if (!selectorSurvives(selector, active)) {
                issues.push(
                    `${name}: comment near line ${span.line} swallows \`${selector} { … }\` `
                    + `and that selector opens no rule in the active sheet — restore the rule or reword the comment (drop the braces)`
                )
            }
        }
    }
    return issues
}

// Refreshed 1550 -> 1560 (2026-09-24 review) after the src/styles/ partial
// split landed: the same work migrated TSX inline styles 4064 -> 3263, and the
// net +10 !important came out of 16k changed CSS lines. The ratchet still caps
// any future growth; bring this number down with the Phase C migration.
// Refreshed 1560 -> 1569 (2026-10-06) for the uncommitted 100-pet-store-mc /
// 110-mc-app-shell / 20-app-shell partial work in the tree at build time.
// Refreshed 1569 -> 1570 (2026-10-07) for the nav-rail first-item top-margin
// reset, which must out-rank the !important generic left-nav-item margin.
// Refreshed 1570 -> 1574 (2026-10-09) so rail flyout items can beat the
// office-theme .sidebar button[aria-current] fill and the violet focus ring.
// Refreshed 1574 -> 1572 (2026-10-09) after dropping the compact-rail popup
// left overrides. Those percentages were viewport-sized on position:fixed.
// Refreshed 1572 -> 1608 (2026-10-13) for the provider-management dialog
// redesign: chips / option buttons / footer CTAs moved from inline styles to
// classes that must out-rank the generic office-ink repaint
// (.settings-panel button:not(...) sets border-color + color on every
// in-panel button, so the dialog's stateful fills pin their colors).
// Refreshed 1608 -> 1598 (2026-10-25 style-unification pass): 10 !important
// came out of the hardcoded-color/radius tokenization in the partials.
// Refreshed 1598 -> 1600 (2026-10-25): assembling the current partials copies
// two "!important" words that already sit in a comment in 120-app-responsive.css.
// The counter matches that text. No new override was added for the share dialog.
// Refreshed 4064 -> 3336 (2026-10-25): the TSX inline-style inventory dropped
// with the provider-management dialog and settings migrations already in tree.
// Refreshed 1600 -> 1596 and 3336 -> 3252 (2026-10-26 notification/mail style
// pass): the bell panel and notice detail moved from inline styles to themed
// classes, which retired the legacy !important panel shell patch as well.
// Refreshed 3252 -> 3260 (2026-10-27): in-flight repair-draft/companion work
// measured 3253 inline styles. Refreshed 3260 -> 3275 (2026-10-31): the
// handoff/collab pass measured 3263 inline styles.
// 3296 -> 3305 (2026-11-12): measured 3297 inline styles.
// 3305 -> 3320 (2026-11-13): screen-open batch measured 3312 inline styles.
// 3320 -> 3330 (2026-11-16): remote LLM codegen SSO fields measured 3321 inline styles.
// 3330 -> 3340 (2026-11-20): problem report mark editor and task model picker measured 3331 inline styles.
// 3340 -> 3350 (2026-11-23): cloud agent manage panel measured 3344 inline styles.
// 3350 -> 3353 (2026-11-24): in-flight work in the tree measured 3353 inline styles.
// 3353 -> 3360 (2026-11-24): remote assistant activity measured 3355 inline styles.
// 3360 -> 3363 (2026-11-24): in-flight cloud-git-connect / task-config work
// measured 3363; the cloud-agent srv-only panel added none.
// 3363 -> 3410 (2026-11-25): cloud git connect dialog, cloud workflow panel & gitlab settings measured 3403 inline styles.
// 3410 -> 3412 (2026-12-02): in-flight WIP (parallel session) measured 3412 inline styles;
// owner to migrate the two back to classes or the baseline drops again at their next cleanup pass.
// 3412 -> 3413 (2026-12-02): MBot create/edit dialog redesign — the identity
// preview's tint ring reads the live selected color via one --bot-sel-color
// inline custom property on the wrap; a per-color class list (10 colors) was
// the only CSS-only alternative and is not worth the churn.
// 3413 -> 3425 (2026-12-09): in-flight WIP (parallel session: 布宝 board /
// workbench / task-list batches) measured 3425 inline styles; owner to
// migrate the twelve back to classes or the baseline drops again at their
// next cleanup pass.
// 1596 -> 1598 (2026-11-19): in-flight expert-share-categories additions added
// two !important uses; the pinned-message banner added none.
// 1598 -> 1602 (2026-11-26): sidebar-collapse shell-width pass edited the four
// breakpoint shell rules in 120-app-responsive.css to consume the
// --mc-sidebar-shell-width var (collapsed columns unmount, so the hardcoded
// calc used to force a dead column back). Editing kept those counts equal; the
// +4 comes from splitting the ≤560px shared selector group so .mc-nav-rail
// keeps its literal 64px while the shell trio is var-ized (3 new declarations
// in the split-off rule + the moved group comment line).
// 1602 -> 1606 (2026-12-17): Paper White default light scheme. The scheme-scoped
// overrides (welcome send disc, execution tasks active pill, white rail against
// the 7% accent bridge wash) must beat the existing !important composer/nav/
// surface rules, so they carry !important themselves; the measured assembled
// App.css count is now 1606.
// 1606 -> 1618 (2026-12-17): Paper White also paints the Bubao workbench
// composer send button (the host opens by default and covers the assistant
// panel, so its send is the first one users see): 12 !important declarations
// for the near-black fill, white mark/spinner, hover border, active and
// disabled state. Measured assembled App.css count was 1618.
// 1618 -> 1607 (2026-12-17 review): the welcome-send and Bubao-send Paper
// White rules were merged into shared selector lists (11 duplicate
// declarations removed, same rendered result). Measured count is now 1607.
const IMPORTANT_BASELINE = 1607
// 3425 -> 3430 (2026-12-09): bubao workbench/board WIP added 5 inline style
// attributes (the count only ratchets up, so this pins the measured value);
// owner to move those inline styles into CSS classes, after which the baseline
// drops back to their previous measurement.
// 3430 -> 3443 (2026-12-16): bubao board/task-record WIP added 13 more inline
// style attributes; same ratchet, same owner-to-migrate expectation.
// 3443 -> 3445 (2026-12-17): merged remote commits (goal/i18n + coding wave)
// added 2 inline style attributes; same ratchet, same owner-to-migrate expectation.
// 3445 -> 3459 (2026-12-17): model-picker popover redesign (role tiles, accent
// wash custom properties, right-side checks) net-added 14 on
// AssistantQuickModelMenuPopover; the component is JS-themed (t.* tokens), so
// wash/ink vars are set inline on the container and consumed by the
// .qs-model-* rules in AI_PANEL_STATIC_STYLE_TEXT.
const INLINE_STYLE_BASELINE = 3459

function countImportant(css) {
    return (css.match(/!important/g) || []).length
}

const appCss = readFileSync(join(root, 'src/App.css'), 'utf8')
const important = countImportant(appCss)
if (important > IMPORTANT_BASELINE) {
    console.error(`App.css !important count ${important} exceeds baseline ${IMPORTANT_BASELINE}`)
    process.exit(1)
}

// Comment-integrity guard, on every manifest partial plus the assembled
// sheet (the assembled scan also covers the generated theme-scheme blocks).
// A stray comment open is invisible in review — the rules it eats still sit
// in the file — so this walks the sheet the way the browser does.
const commentIssues = []
const stylesDir = join(root, 'src', 'styles')
const appCssManifest = JSON.parse(readFileSync(join(stylesDir, 'app-css.manifest.json'), 'utf8'))
for (const entry of appCssManifest) {
    if (typeof entry !== 'string') continue
    for (const issue of commentSwallowIssues(readFileSync(join(stylesDir, entry), 'utf8'), `src/styles/${entry}`)) {
        commentIssues.push(issue)
    }
}
for (const issue of commentSwallowIssues(appCss, 'src/App.css')) commentIssues.push(issue)
if (commentIssues.length > 0) {
    for (const issue of commentIssues) console.error(issue)
    process.exit(1)
}

// Same extraction as scripts/inventory-inline-styles.mjs.
function extractObjects(code) {
    const hits = []
    const needle = 'style={{'
    let i = 0
    while ((i = code.indexOf(needle, i)) !== -1) {
        let depth = 2
        let j = i + needle.length
        while (j < code.length && depth > 0) {
            const ch = code[j]
            if (ch === '{') depth++
            else if (ch === '}') depth--
            j++
        }
        hits.push(j)
        i = j
    }
    return hits.length
}

function listTsx(dir) {
    const out = []
    for (const name of readdirSync(dir, {withFileTypes: true})) {
        const p = join(dir, name.name)
        if (name.isDirectory()) {
            if (name.name === 'node_modules' || name.name.startsWith('.')) continue
            out.push(...listTsx(p))
        } else if (name.name.endsWith('.tsx')) {
            out.push(p)
        }
    }
    return out
}

let inlineStyles = 0
for (const file of listTsx(join(root, 'src'))) {
    inlineStyles += extractObjects(readFileSync(file, 'utf8'))
}
if (inlineStyles > INLINE_STYLE_BASELINE) {
    console.error(`TSX inline style attributes ${inlineStyles} exceed baseline ${INLINE_STYLE_BASELINE}`)
    process.exit(1)
}

console.log(`css discipline ok: !important=${important}/${IMPORTANT_BASELINE}, inline styles=${inlineStyles}/${INLINE_STYLE_BASELINE}`)

# pipewisp

## 共通: 仕事の進め方

依頼から目的、成果物、完了と言える観測結果を読み取り、それが揃うまで進める。計画や調査だけが依頼なら、その結果が成果物になる。足りない情報は仕様・コード・実行結果から補い、妥当で取り消せる判断は自分で進める。

- 失敗や指摘は再現し、原因から直して再検証する。基準を弱めて通さない。行き詰まったら範囲内で別の方法を試し、独立した作業は先に進める。
- 完了時は結果と根拠、重要な仮定、未確認の点を示す。進めない場合は、試したことと再開に必要な条件を示す。
- **判断の境界** — 他者の変更を守る。調査でも決まらず成果を左右する選択、依頼外の公開仕様変更、未承認の破壊的操作や外部公開は該当部分だけ保留し、理由と推奨案を示して確認する。承認済みの範囲は再確認しない。

## 共通: 委譲

作業の規模とリスクに応じて、広範な調査は `explorer`、まとまった実装は `coder`、独立した品質検証と依頼されたレビューは `reviewer` に委譲する。難しい設計判断は `advisor` に相談する。軽微な作業は直接処理する。委譲時は担当範囲と完了条件を共有し、統合後の差分と結果を確認する。

## 共通: 変更とレビュー対応

- 変更は目的に必要な範囲に収まり、呼び出し元・テスト・文書・例が整合する。置き換えで不要になった実装や重複テストは、互換性と固有の検証範囲を確認して整理する。
- 振る舞いの変更は[テスト駆動開発](https://t-wada.hatenablog.jp/entry/canon-tdd-by-kent-beck)を基本とする。期待する挙動と境界条件を洗い出し、意図した失敗を確かめてから最小の修正で通し、整理する。内部構造のテストは並行処理や解放漏れなど外から確認しにくい性質に絞る。
- コミットは実装とテストを論点ごとにまとめ、レビュー対応は別コミットにする。指摘を現行差分で確認し、対応後は許可された範囲で push・返信し、対象テストと CI が通ったスレッドだけ解決する。

## pipewisp 固有: 仕様と設計

公開仕様は [pipewisp の仕様](docs/SPEC.md) を正とする。README は英語の利用者向けの使い方と注意点を扱い、厳密な契約は `docs/SPEC.md` に従う。ツール群の[共通インターフェース仕様](https://github.com/zaubermaerchen/docs/blob/main/pipeline-tools/interface-spec.md)との対応も `docs/SPEC.md` に記載する。

実装判断は [Design Principles](https://github.com/zaubermaerchen/pipewisp/wiki/Design-Principles) に従う。詳細な背景と判断理由は Wiki を正とする。

- stdout は元のストリームを byte-for-byte で渡すデータパス専用とし、hook 出力や診断を混ぜない。pipewisp を挟んでも、下流が受け取る入力を変えないため。
- hook は stream transformation ではなく lifecycle side effect として扱い、原則 synchronous に実行する。順序と完了の意味を明確にし、後始末と終了の動作を予測できるようにするため。
- 本体機能を増やす前に Unix pipe や複数の pipewisp による composition を優先し、core を汎用 event processor / workflow engine 化しない。プロセスを分ければ、コマンド、タイムアウト、エラー方針を個別に決められるため。
- 通知、LED、metrics などを組み込まず、外部 hook に汎用の `PIPEWISP_*` context を提供する。連携先のプロトコルや方針を pipewisp が知らずに済むため。
- lifecycle event は、composition では自然に表現できない stream lifecycle 上の意味がある場合に限って追加する。汎用の event 購読の仕組みにしないため。
- native multiple-hook support は、shared lifecycle state など composition で表現できない具体的要件が現れるまで追加しない。今の用途は複数の pipewisp をつなげば足りるため。

## pipewisp 固有: 実装と検証

- Go のビルドタグはファイル先頭に置き、各ファイルの責務は `package` 宣言の直後に短く記す。パッケージ全体の説明は宣言の直前に置く。並行処理や OS 固有の処理など、意図が読み取りにくい箇所では、その処理が必要な理由を説明する。
- 差分は `git diff --check` で確認する。Go の変更は `scripts/check.sh`、並行処理には `go test -race ./...` も使う。Go の変更があるブランチでは、終了時に hook も `scripts/check.sh` を実行する。OS 固有の変更は対象環境でテストするかクロスコンパイルし、実行の有無を区別する。
- PR の検証では最新コミットの CI（Quality、Ubuntu・macOS・Windows の Test、Race）を確認する。未実行・保留・失敗は成功に含めない。

## pipewisp 固有: エージェント設定

Codex と Claude Code で同名の役割（`.codex/agents/` と `.claude/agents/`）の指示を揃え、スキル本文（`.agents/skills/` と `.claude/skills/`）は同一に保つ。両方を一緒に更新し、設定の構文・参照先・内容の一致を確認する。レビューで重視する点は `REVIEW.md` に書く。

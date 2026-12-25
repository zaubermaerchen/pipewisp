# pipewisp

## 仕様と設計

公開仕様は [pipewisp の仕様](docs/SPEC.md) を正とする。README は英語の利用者向けの使い方と注意点を扱い、厳密な契約は `docs/SPEC.md` に従う。ツール群の[共通インターフェース仕様](https://github.com/zaubermaerchen/docs/blob/main/pipeline-tools/interface-spec.md)との対応も `docs/SPEC.md` に記載する。

実装判断は [Design Principles](https://github.com/zaubermaerchen/pipewisp/wiki/Design-Principles) に従う。詳細な背景と判断理由は Wiki を正とする。

- stdout は元のストリームを byte-for-byte で渡すデータパス専用とし、hook 出力や診断を混ぜない。pipewisp を挟んでも、下流が受け取る入力を変えないため。
- hook は stream transformation ではなく lifecycle side effect として扱い、原則 synchronous に実行する。順序と完了の意味を明確にし、後始末と終了の動作を予測できるようにするため。
- 本体機能を増やす前に Unix pipe や複数の pipewisp による composition を優先し、core を汎用 event processor / workflow engine 化しない。プロセスを分ければ、コマンド、タイムアウト、エラー方針を個別に決められるため。
- 通知、LED、metrics などを組み込まず、外部 hook に汎用の `PIPEWISP_*` context を提供する。連携先のプロトコルや方針を pipewisp が知らずに済むため。
- lifecycle event は、composition では自然に表現できない stream lifecycle 上の意味がある場合に限って追加する。汎用の event 購読の仕組みにしないため。
- native multiple-hook support は、shared lifecycle state など composition で表現できない具体的要件が現れるまで追加しない。今の用途は複数の pipewisp をつなげば足りるため。

## 実装と検証

- Go のビルドタグはファイル先頭に置き、各ファイルの責務は `package` 宣言の直後に短く記す。パッケージ全体の説明は宣言の直前に置く。並行処理や OS 固有の処理など、意図が読み取りにくい箇所では、その処理が必要な理由を説明する。
- 差分は `git diff --check` で確認する。Go の変更は `scripts/check.sh`、並行処理には `go test -race ./...` も使う。Go の変更があるブランチでは、終了時に hook も `scripts/check.sh` を実行する。OS 固有の変更は対象環境でテストするかクロスコンパイルし、実行の有無を区別する。
- declscope は宣言単位またはファイル単位で指定する。`cli.go` は `private`、`idle_copy.go` は `shared(test)` をファイルの既定とし、他の本番ファイルから使う入口だけに `//declscope:shared` を付ける。
- `lifecycleState` の開始時刻と出力済みバイト数には他の本番ファイルから直接アクセスしない。経過時間とバイト数は `snapshot` で取得し、出力は `writer` を通す。`//declscope:shared(test)` で同じパッケージのテストからの直接参照を許可している。
- PR の検証では最新コミットの CI（Quality、Declaration boundaries、Ubuntu・macOS・Windows の Test、Race）を確認する。未実行・保留・失敗は成功に含めない。

## エージェント設定

仕事の進め方などの共通の指示、サブエージェントの役割、スキル、終了時の hook の本体は [sbx-kits](https://github.com/zaubermaerchen/sbx-kits) の `agent-config` で管理する。このリポジトリには複製を置かず、pipewisp だけの決まりをこのファイルに、レビューで重視する点を `REVIEW.md` に書く。

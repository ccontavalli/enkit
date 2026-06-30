def _bin_relative_path(ctx, file):
    """Returns a file path relative to the rules_js launcher working directory."""
    prefix = ctx.bin_dir.path + "/"
    if file.path.startswith(prefix):
        return file.path[len(prefix):]

    up = "/".join([".." for _ in ctx.bin_dir.path.split("/")])
    return up + "/" + file.path

def _esbuild_html_template_impl(ctx):
    """Rewrites one HTML template using the metafile from one esbuild target."""
    metafiles = [
        f
        for f in ctx.files.metafile
        if f.basename.endswith("_metadata.json")
    ]
    if len(metafiles) != 1:
        fail("metafile must provide exactly one *_metadata.json file, got %d" % len(metafiles))
    metafile = metafiles[0]

    output_name = ctx.attr.out
    if not output_name:
        output_name = ctx.label.name + ".html"
    out = ctx.actions.declare_file(output_name)

    strip_prefix = ctx.attr.strip_prefix
    if strip_prefix == "" and ctx.label.package:
        strip_prefix = ctx.label.package + "/"

    args = ctx.actions.args()
    args.add("--template", _bin_relative_path(ctx, ctx.file.template))
    args.add("--metafile", _bin_relative_path(ctx, metafile))
    args.add("--out", _bin_relative_path(ctx, out))
    if strip_prefix:
        args.add("--strip-prefix", strip_prefix)

    rewriter = ctx.attr._rewriter[DefaultInfo].files_to_run
    ctx.actions.run(
        executable = rewriter,
        tools = [rewriter],
        inputs = [ctx.file.template, metafile],
        outputs = [out],
        arguments = [args],
        env = {
            "BAZEL_BINDIR": ctx.bin_dir.path,
        },
        mnemonic = "EsbuildHtmlTemplate",
        progress_message = "Rewriting HTML asset references in %s" % ctx.file.template.short_path,
    )

    return [DefaultInfo(files = depset([out]))]

esbuild_html_template = rule(
    implementation = _esbuild_html_template_impl,
    attrs = {
        "metafile": attr.label(
            mandatory = True,
            doc = "The esbuild target that provides one *_metadata.json file.",
        ),
        "out": attr.string(
            doc = "Output HTML filename. Defaults to <target name>.html.",
        ),
        "strip_prefix": attr.string(
            doc = "Prefix stripped from esbuild output paths before substitution. Defaults to the current package path.",
        ),
        "template": attr.label(
            allow_single_file = True,
            mandatory = True,
            doc = "HTML template containing %%asset:path%% references.",
        ),
        "_rewriter": attr.label(
            default = Label("//bazel/esbuild_assets:rewrite_html"),
            executable = True,
            cfg = "exec",
        ),
    },
)

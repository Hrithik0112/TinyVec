import {readFile, writeFile} from "node:fs/promises";
import {build} from "esbuild";

await build({
  entryPoints: ["src/main.jsx"],
  outfile: "../assets/app.js",
  bundle: true,
  minify: true,
  jsx: "automatic",
  target: "es2022",
  legalComments: "eof",
  loader: {".woff2": "file"},
  assetNames: "[name]",
  define: {"process.env.NODE_ENV": JSON.stringify("production")},
});

const dependencies = ["react", "react-dom", "scheduler", "@fontsource-variable/geist", "@fontsource-variable/geist-mono"];
const licenses = await Promise.all(dependencies.map(async (name) => {
  const notice = await readFile(`node_modules/${name}/LICENSE`, "utf8");
  return `${name}\n${notice.trim()}`;
}));
await writeFile("../assets/licenses.txt", `${licenses.join("\n\n")}\n`);

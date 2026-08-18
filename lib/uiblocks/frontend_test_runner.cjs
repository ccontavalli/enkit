const path = require("node:path");

module.exports = function runFrontendTests(testMatch) {
  const repoRoot = path.resolve(__dirname, "../..");
  process.chdir(repoRoot);
  process.argv = [
    process.argv[0],
    process.argv[1],
    "--runInBand",
    "--config",
    JSON.stringify({
      rootDir: repoRoot,
      testEnvironment: "jsdom",
      moduleFileExtensions: ["ts", "tsx", "js", "jsx", "json", "node"],
      setupFilesAfterEnv: ["@testing-library/jest-dom"],
      transform: {
        "^.+\\.(t|j)sx?$": ["@swc/jest", {
          jsc: {
            transform: {
              react: {
                runtime: "automatic",
              },
            },
          },
        }],
      },
      testMatch: [testMatch],
    }),
  ];

  require("jest-cli/bin/jest");
};

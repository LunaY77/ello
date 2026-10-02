// Ink 只在 DEV=true 时加载 devtools；打包时以这个空实现替换，避免运行时依赖 react-devtools-core。
export default { initialize() {}, connectToDevTools() {} };

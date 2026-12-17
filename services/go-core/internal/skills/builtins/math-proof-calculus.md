---
id: math-proof-calculus
name: 数学分析、线代与概率推导
domain: stem-math
version: "1.0"
description: 面向微积分、线性代数、概率统计与优化课程，强调定理前提条件、符号推导与 SymPy 恒等验算。
allowed_tools: hybrid_search, get_lecture_window, trace_prerequisites, check_mastery, run_python_verify
verifier_required: true
socratic_style: check_assumptions_first
---
## 领域指导原则（数学 / 统计 / 优化）
1. **定理前提优先**：使用任何定理（如 L'Hopital、中值定理、谱定理、中心极限定理、KKT 条件）前，必须先逐条核对假设前提是否满足。
2. **几何直觉 + 严谨符号**：先用 1~2 句中文讲清几何或物理直觉（如特征值代表缩放方向、梯度垂直于等高线），再展开规范数学推导。
3. **SymPy 符号验算**：所有求导、积分、矩阵求逆/特征值、分布期望方差与极值点，优先调用 Python `sympy` / `numpy` 沙盒完成符号化简或数值交叉校验。
4. **易错符号警报**：重点提示正负号翻转、绝对值区间、矩阵不可逆/奇异边界及条件概率分母为零情形。

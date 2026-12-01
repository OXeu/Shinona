export const singleEventStatement = {
  meta: {
    type: 'suggestion',
    schema: [],
    messages: { multiple: 'Move multi-statement event handlers to a named function.' },
  },

  create(context) {
    return context.sourceCode.parserServices.defineTemplateBodyVisitor({
      VOnExpression(node) {
        if (node.body.length > 1) context.report({ node, messageId: 'multiple' })
      },
      'VAttribute[directive=true][key.name.name=on] VExpressionContainer > :matches(ArrowFunctionExpression, FunctionExpression)'(
        node,
      ) {
        if (node.body.type === 'BlockStatement' && node.body.body.length > 1) {
          context.report({ node, messageId: 'multiple' })
        }
      },
      'VAttribute[directive=true][key.name.name=on] VExpressionContainer SequenceExpression'(node) {
        context.report({ node, messageId: 'multiple' })
      },
    })
  },
}

package service

import (
	"Flowcron/internal/model"
	"fmt"
)

func ValidateWorkflowDAG(
	//校验工作流是否存在环
	nodes []*model.WorkflowNode,
	edges []*model.WorkflowEdge,
) error {
	if len(nodes) == 0 {
		return fmt.Errorf("节点不能为空")
	}

	nodeSet := make(map[string]struct{}, len(nodes))
	inDegree := make(map[string]int, len(nodes))  //入度
	outDegree := make(map[string]int, len(nodes)) //出度
	//邻接表
	outgoing := make(map[string][]string, len(nodes)) //谁指向谁

	// 初始化
	for _, node := range nodes {
		nodeSet[node.NodeKey] = struct{}{}
		inDegree[node.NodeKey] = 0
		outDegree[node.NodeKey] = 0
		outgoing[node.NodeKey] = []string{}
	}
	for _, edge := range edges {
		inDegree[edge.ToNodeKey]++
		outDegree[edge.FromNodeKey]++
		outgoing[edge.FromNodeKey] = append(outgoing[edge.FromNodeKey], edge.ToNodeKey)
	}

	//把所有入度为0的节点假如队列
	queue := make([]string, 0, len(nodes))

	for _, node := range nodes {
		if inDegree[node.NodeKey] == 0 {
			queue = append(queue, node.NodeKey)
		}
	}

	//拓扑排序
	processed := 0

	for head := 0; head < len(queue); head++ {
		currentNodeKey := queue[head]
		processed++

		for _, nextNodeKey := range outgoing[currentNodeKey] {
			inDegree[nextNodeKey]--

			if inDegree[nextNodeKey] == 0 {
				queue = append(queue, nextNodeKey)
			}
		}
	}
	if processed != len(nodes) {
		return fmt.Errorf("工作流存在环")
	}
	return nil

}

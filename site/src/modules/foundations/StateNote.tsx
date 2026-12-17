/** The note of a foundation whose state may lack resources. */
export const StateNote: React.FC = () => {
	return (
		<p className="m-0 mt-2 text-content-secondary">
			The newest apply or destroy left no state, or its Terraform was killed. If
			Terraform created resources that the state lacks, import them and push the
			state before the next apply.
		</p>
	);
};
